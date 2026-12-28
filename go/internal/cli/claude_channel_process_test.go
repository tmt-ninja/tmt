//go:build darwin || linux

package cli

import (
	"bufio"
	"database/sql"
	"encoding/json"

	"flag"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// A foreground Claude peer. Only the client is simulated: the actual MCP
// command and arguments come from the launch, and the server is its child.
func claudePeer(t *testing.T) {
	args := flag.Args()
	log := os.Getenv("TMT_TEST_CLAUDE_LOG")
	out, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	record := func(event string, fields map[string]any) {
		if fields == nil {
			fields = map[string]any{}
		}
		fields["event"], fields["pid"] = event, os.Getpid()
		if err := json.NewEncoder(out).Encode(fields); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan struct{})
	defer close(done)
	lines := func(r io.Reader) <-chan string {
		ch := make(chan string)
		go func() {
			defer close(ch)
			scanner := bufio.NewScanner(r)
			for scanner.Scan() {
				select {
				case ch <- scanner.Text():
				case <-done:
					return
				}
			}
		}()
		return ch
	}
	input := lines(os.Stdin)
	var frames <-chan string
	var server *exec.Cmd
	var send *json.Encoder
	if i := slices.Index(args, "--mcp-config"); i >= 0 {
		var cfg struct {
			MCPServers map[string]struct {
				Command string
				Args    []string
			}
		}
		if err := json.Unmarshal([]byte(args[i+1]), &cfg); err != nil {
			t.Fatal(err)
		}
		spec := cfg.MCPServers["tmt"]
		if spec.Command != os.Getenv("TMT_TEST_CLAUDE_CLI") || !slices.Contains(spec.Args, "__channel-server") {
			t.Fatalf("unexpected MCP config %v", spec)
		}
		idx := slices.Index(args, "--dangerously-load-development-channels")
		if idx < 0 {
			t.Fatal("missing opt-in")
		}
		if socket := os.Getenv("TMT_TEST_CLAUDE_MCP_SOCKET"); socket != "" {
			conn, err := net.DialTimeout("unix", socket, 5*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			frames = lines(conn)
			send = json.NewEncoder(conn)
			record("launch", map[string]any{"channel": args[idx+1]})
		} else {
			server = exec.Command(spec.Command, spec.Args...)
			server.Env = os.Environ()
			server.Stderr = os.Stderr
			stdin, err := server.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			stdout, err := server.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := clitest.Start(server); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if server.ProcessState == nil {
					_ = server.Process.Kill()
					_ = server.Wait()
				}
			}()
			record("launch", map[string]any{"channel": args[idx+1], "strictMcpConfig": slices.Contains(args, "--strict-mcp-config"), "serverArgs": spec.Args, "server": server.Process.Pid})
			frames = lines(stdout)
			send = json.NewEncoder(stdin)
			defer func() {
				_ = stdin.Close()
				if server.ProcessState == nil {
					timer := time.AfterFunc(5*time.Second, func() { _ = server.Process.Kill() })
					err := server.Wait()
					timer.Stop()
					if err != nil {
						t.Errorf("channel shutdown: %v", err)
					}
				}
			}()
		}
		if err := send.Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "claude-code", "version": os.Getenv("TMT_TEST_CLAUDE_VERSION")}}}); err != nil {
			t.Fatal(err)
		}

	} else {
		record("launch", map[string]any{"channel": nil})
	}
	fmt.Print("\r\n❯ \r\n")
	record("started", map[string]any{"args": args, "parent": os.Getppid()})
	var announce <-chan time.Time
	stall := os.Getenv("TMT_TEST_STALL_HINT") != ""
	// Below the hook fixture this is one half of the agent. A stop signals the
	// other half, the parent, and a real agent would be gone with that.
	_, half := os.LookupEnv("TMT_TEST_CLAUDE_MOCK")
	parent := os.Getppid()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if half && os.Getppid() != parent {
				return
			}
			if screen, err := os.ReadFile(log + ".screen"); err == nil {
				if err := os.Remove(log + ".screen"); err != nil {
					t.Fatal(err)
				}
				fmt.Print("\x1b[2J\x1b[H" + string(screen))
			}
			if data, err := os.ReadFile(log + ".hook"); err == nil {
				if err := os.Remove(log + ".hook"); err != nil {
					t.Fatal(err)
				}
				if os.Getenv("TMT_TEST_INSTALLED_HOOKS") != "" {
					runClaudeCallbacks(t, args, jsonObject(t, string(data)), record)
					record("hook-recorded", map[string]any{"stdout": ""})
					continue
				}
				cmd := exec.Command(os.Getenv("TMT_TEST_CLAUDE_CLI"), "__hook", "claude")
				// A callback that spent its work budget says so on stderr, which
				// tells it apart from a refused admission.
				cmd.Env = append(os.Environ(), "TMT_HOOK_DEBUG=1")
				cmd.Stdin = strings.NewReader(string(data))
				var diag strings.Builder
				cmd.Stderr = &diag
				started := time.Now()
				output, err := clitest.Output(cmd)
				if err != nil || diag.Len() > 0 {
					record("hook-error", map[string]any{"stderr": diag.String(), "err": fmt.Sprint(err), "elapsed": time.Since(started).String()})
				} else {
					record("hook-recorded", map[string]any{"stdout": string(output)})
				}
			}
			if _, err := os.Stat(log + ".quit"); err == nil {
				return
			}
		case text, ok := <-input:
			if !ok {
				input = nil
				continue
			}
			record("paste", map[string]any{"line": text})
			if text == "/exit" { // The provider's own quit command.
				return
			}
		case <-announce:
			announce = nil
			if err := send.Encode(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}); err != nil {
				t.Fatal(err)
			}
			record("initialized-sent", nil)
		case line, ok := <-frames:
			if !ok {
				frames = nil
				if server != nil {
					_ = server.Wait()
				}
				record("server-exit", nil)
				continue
			}
			msg := jsonValue(t, []byte(line)).(map[string]any)
			if msg["id"] == float64(1) {
				if msg["result"] == nil {
					t.Fatalf("initialize: %s", line)
				}
				record("initialize-result", nil)
				switch os.Getenv("TMT_TEST_CLAUDE_HANDSHAKE") {
				case "never":
				case "delay":
					announce = time.After(1500 * time.Millisecond)
				default:
					announce = time.After(0)
				}
			} else if msg["method"] == "notifications/claude/channel" {
				content := field(msg, "params.content").(string)
				event, evidence := claudeHint(t, content)
				record("channel", map[string]any{"content": content})
				if stall {
					// Simulate a descheduled reader between the timeout hint and the answer.
					stall = false
					<-time.After(3 * time.Second)
				}
				if event != "" {
					record(event, evidence)
				}
				m := regexp.MustCompile(regexp.QuoteMeta(flavor.Binary) + " reply (\\S+) --receipt (\\S+) --message <text>").FindStringSubmatch(content)
				if m != nil && os.Getenv("TMT_TEST_CLAUDE_NO_REPLY") == "" {
					cmd := exec.Command(os.Getenv("TMT_TEST_CLAUDE_CLI"), "reply", m[1], "--receipt", m[2], "--message", "channel-ok", "--json")
					cmd.Env = os.Environ()
					reply, err := clitest.CombinedOutput(cmd)
					record("reply", map[string]any{"requestId": m[1], "ok": err == nil, "stdout": string(reply)})
				}
			}
		}
	}
}

type claudeWorld struct {
	*cliProcessWorld
	server *tmuxtest.Server
	trace  *tmuxTrace
	fake   string
}

func claudeCase(t *testing.T, fn func(*claudeWorld)) {
	t.Helper()
	t.Parallel()
	runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
		// Keep the binding UUID and .sock within the Darwin sun_path bound.
		root, err := os.MkdirTemp("", "tmt-cc-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			// A final flusher can be closing its last SQLite file after the foreground exits.
			waitWithin(t, 5*time.Second, "private Claude root removed", func() bool { return os.RemoveAll(root) == nil })
		})
		w.root, w.config, w.database = root, filepath.Join(root, "config.json"), filepath.Join(root, filepath.Base(w.database))
		w.env[flavor.EnvHome] = root
		writeFixture(t, w.config, `{"experimental":{"channel":true}}`)
		base, server := w.paneCaller()
		base, trace := traceTmux(t, base)
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		fake := filepath.Join(root, "bin", "claude")
		linkFixtureScript(t, fake, `#!/bin/sh
if [ "$1" = -- ]; then shift; fi
if [ "$1" = --version ]; then echo "$TMT_TEST_CLAUDE_VERSION (Claude Code)"; exit 0; fi
export TMT_GO_CLI_TEST_ADAPTER=1 TMT_TEST_CLAUDE_PEER=1
exec `+shellWord(self)+` -test.run='^TestClaudeChannelProcess$' -- "$@"
`)
		base.env["PATH"] = filepath.Dir(fake) + ":" + base.env["PATH"]
		fn(&claudeWorld{base, server, trace, fake})
	})
}

type claudeSeat struct {
	*claudeWorld
	pane, log string
	step      runStep
	loop      *runLoop
}

func (c *claudeWorld) launch(name string, channel bool, extra map[string]string) *claudeSeat {
	pane, loop := c.runLoopPane(c.cliProcessWorld, c.server, nil)
	s := &claudeSeat{claudeWorld: c, pane: pane, loop: loop}
	args := []string{"run"}
	if channel {
		args = append(args, "--channel")
	}
	if name == "" {
		args = append(args, "-s", "claude")
	} else {
		args = append(args, "-s", name, c.fake)
	}
	s.start(extra, args...)
	return s
}

func (s *claudeSeat) start(extra map[string]string, args ...string) {
	s.log = filepath.Join(s.root, fmt.Sprintf("p%s-%d", s.pane, s.loop.n)+".log")
	home := filepath.Join(s.loop.dir, "home")
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0700); err != nil {
		s.t.Fatal(err)
	}
	env := map[string]string{"TMPDIR": os.TempDir(), "HOME": home, "CLAUDE_CONFIG_DIR": filepath.Join(home, ".claude"), "TMT_TEST_CLAUDE_DB": s.database, "TMT_TEST_CLAUDE_LOG": s.log, "TMT_TEST_CLAUDE_VERSION": "2.1.285", "TMT_TEST_CLAUDE_CLI": s.executable}
	maps.Copy(env, extra)
	s.step = s.loop.startWith(env, args...)
}

func (s *claudeSeat) events(event string) []map[string]any {
	return (codexSession{log: s.log}).events(s.t, event)
}

func (s *claudeSeat) requireRunning() {
	s.t.Helper()
	if code, ended := s.step.ended(); ended {
		s.t.Fatalf("launch exited %s: %s", code, s.capture())
	}
}

func (s *claudeSeat) wait(event string) map[string]any {
	s.t.Helper()
	waitWithin(s.t, 15*time.Second, event, func() bool {
		s.requireRunning()
		return len(s.events(event)) > 0
	})
	return s.events(event)[0]
}

func (s *claudeSeat) capture() string {
	return s.server.Run("capture-pane", "-p", "-J", "-S", "-100", "-t", s.pane)
}

func (s *claudeSeat) running() {
	s.t.Helper()
	waitWithin(s.t, 15*time.Second, "foreground admitted", func() bool { return s.withPane(s.pane).jsonCommand("whoami")["sessionState"] == "running" })
}

func (s *claudeSeat) ready() {
	s.t.Helper()
	s.wait("initialized-sent")
	s.running()
	waitWithin(s.t, 15*time.Second, "Claude enrollment", func() bool {
		for _, r := range s.records() {
			if field(r, "pane.paneId") == s.pane && r["claude"] != nil {
				return true
			}
		}
		return false
	})
}

func (c *claudeWorld) files() []string {
	entries, err := os.ReadDir(filepath.Join(c.root, "channels"))
	if err != nil && !os.IsNotExist(err) {
		c.t.Fatal(err)
	}
	var files []string
	for _, e := range entries {
		if e.Name() != ".lock" {
			files = append(files, filepath.Join(c.root, "channels", e.Name()))
		}
	}
	return files
}

func (c *claudeWorld) records() []map[string]any {
	var rows []map[string]any
	for _, file := range c.files() {
		if strings.HasSuffix(file, ".json") {
			rows = append(rows, jsonValue(c.t, mustRead(c.t, file)).(map[string]any))
		}
	}
	return rows
}

func (c *claudeWorld) record() map[string]any {
	c.t.Helper()
	rows := c.records()
	if len(rows) != 1 {
		c.t.Fatalf("enrollments %v", rows)
	}
	return rows[0]
}

func (s *claudeSeat) quit() {
	s.t.Helper()
	writeFixture(s.t, s.log+".quit", "")
	if code := s.step.wait(); code != "0" {
		s.t.Fatalf("quit %s: %s", code, s.capture())
	}
}

func (s *claudeSeat) none(events ...string) {
	s.t.Helper()
	for _, event := range events {
		if got := s.events(event); len(got) > 0 {
			s.t.Fatalf("unexpected %s: %v", event, got)
		}
	}
}

func (s *claudeSeat) received(event, key, text string, count int) {
	s.t.Helper()
	waitWithin(s.t, 10*time.Second, fmt.Sprintf("%s %q", event, text), func() bool {
		rows := s.events(event)
		if count > 0 && len(rows) != count {
			return false
		}
		return slices.ContainsFunc(rows, func(row map[string]any) bool { return strings.Contains(row[key].(string), text) })
	})
}

func (c *claudeWorld) clean() {
	c.t.Helper()
	waitWithin(c.t, 10*time.Second, "channel cleanup", func() bool {
		if len(c.files()) != 0 {
			return false
		}
		// Match the actual server argv, not a provider's JSON settings.
		// pgrep -l only prints the command name on Linux.
		ps := c.tool("/usr/bin/pgrep", "-f", "[[:space:]]__channel-server[[:space:]].*"+regexp.QuoteMeta(c.root))
		if ps.ExitCode != 0 && ps.ExitCode != 1 {
			c.t.Fatal("cannot verify channel server cleanup")
		}
		return ps.ExitCode == 1
	})
}

func TestClaudeChannelProcess(t *testing.T) {
	if os.Getenv("TMT_TEST_CLAUDE_PEER") == "1" {
		claudePeer(t)
		return
	}
	if flavor.Trial {
		t.Skip("channels are not in the trial build")
	}
	t.Parallel()
	for _, tc := range []struct {
		name string
		test func(*claudeWorld)
	}{
		{"automatic_name", (*claudeWorld).automatic},
		{"unknown_provider", (*claudeWorld).unknown},
		{"disabled_resume", (*claudeWorld).disabled},
		{"plain", (*claudeWorld).plain},
		{"handshake_race", (*claudeWorld).early},
		{"newer", (*claudeWorld).newer},
	} {
		t.Run(tc.name, func(t *testing.T) { claudeCase(t, tc.test) })
	}
	for _, name := range []string{"Silent", "Orphan", "Forged", "Paused", "Marked", "Rebound"} {
		t.Run(name, func(t *testing.T) { claudeCase(t, func(c *claudeWorld) { c.refused(name) }) })
	}
	for _, version := range []string{"2.1.284", "2.0.999", "3.0.0"} {
		t.Run("unsupported/"+version, func(t *testing.T) {
			claudeCase(t, func(c *claudeWorld) {
				t := c.t
				s := c.launch("Nope", true, map[string]string{"TMT_TEST_CLAUDE_VERSION": version})
				if s.step.wait() != "1" || !strings.Contains(s.capture(), "outside the supported channel range") || len(c.files()) != 0 {
					t.Fatalf("unexpected launch %s", s.capture())
				}
				if _, err := os.Stat(s.log); !os.IsNotExist(err) {
					t.Fatal("provider launched")
				}
			})
		})
	}
	t.Run("enrolled", func(t *testing.T) {
		claudeCase(t, func(c *claudeWorld) {
			t := c.t
			s := c.launch("Worker", true, nil)
			s.ready()
			if field(c.record(), "claude.pid") != s.events("started")[0]["pid"] {
				t.Fatal("wrong MCP parent")
			}
			requireSubset(t, s.events("launch")[0], map[string]any{"channel": "server:tmt", "strictMcpConfig": false})
			r := c.jsonCommand("talk", "Worker", "hello channel", "--timeout", "20s")
			requireSubset(t, r, map[string]any{"status": "completed", "response": "channel-ok", "deliveryState": "uncertain"})
			s.received("channel", "content", "hello channel", 1)
			s.none("paste")
			for i, target := range []string{"Worker", s.pane} {
				text := []string{"second message", "raw pane message"}[i]
				result := c.jsonCommand("talk", target, text, "--detach")
				if _, fallback := result["channelFallback"]; fallback || result["deliveryState"] != "uncertain" {
					t.Fatal(result)
				}
				s.received("channel", "content", text, i+2)
			}
			s.none("paste")
			s.quit()
			c.clean()
		})
	})
}

func (c *claudeWorld) automatic() {
	t := c.t
	s := c.launch("", true, nil)
	s.ready()
	before := c.record()
	caller := c.withPane(s.pane)
	old := caller.jsonCommand("whoami")
	if !regexp.MustCompile("^claude-[0-9a-f]{12}$").MatchString(old["name"].(string)) {
		t.Fatal(old)
	}
	requireSubset(t, caller.jsonCommand("this", "Channel Reviewer"), map[string]any{"id": old["id"], "name": "Channel Reviewer", "lifetime": "saved"})
	if !reflect.DeepEqual(c.record(), before) {
		t.Fatal("naming changed the enrollment")
	}
	requireSubset(t, c.jsonCommand("talk", "Channel Reviewer", "after naming", "--timeout", "20s"), map[string]any{"status": "completed", "response": "channel-ok"})
	s.received("channel", "content", "after naming", 1)
	s.none("paste")
	s.quit()
	c.clean()
}

func (c *claudeWorld) unknown() {
	s := c.launch("UnknownProvider", true, nil)
	s.ready()
	c.trace.clear()
	for _, transition := range []any{"ended", nil} {
		value := "NULL"
		if transition != nil {
			value = "'ended'"
		}
		// The live provider can still be committing its automatic reply.
		// Match the Docker fixture's better-sqlite3 default lock wait on
		// this private setup connection only.
		c.mutate("PRAGMA busy_timeout = 5000",
			"UPDATE bindings SET runtime_state='unknown',last_transition="+value+" WHERE identity_id=(SELECT id FROM identities WHERE name='UnknownProvider')")
		msg := "channel with Unknown provider transition " + value
		requireSubset(c.t, c.jsonCommand("talk", "UnknownProvider", msg, "--detach"), map[string]any{"status": "sent", "pane": s.pane})
		s.withinFive("channel", "content", msg)
		s.noWrite()
		row := c.rows("SELECT runtime_state,last_transition FROM bindings WHERE identity_id=(SELECT id FROM identities WHERE name='UnknownProvider')")[0]
		if row["runtime_state"] != "unknown" || row["last_transition"] != transition {
			c.t.Fatal(row)
		}
	}
	s.quit()
	c.clean()
}

func (s *claudeSeat) noWrite() {
	s.t.Helper()
	if w := writes(s.trace, s.pane); len(w) > 0 {
		s.t.Fatalf("unexpected terminal writes: %v", w)
	}
}

func (s *claudeSeat) withinFive(event, key, text string) {
	s.t.Helper()
	waitWithin(s.t, 5*time.Second, text, func() bool {
		return slices.ContainsFunc(s.events(event), func(e map[string]any) bool { return strings.Contains(e[key].(string), text) })
	})
}

func (c *claudeWorld) recordPath() string {
	return filepath.Join(c.root, "channels", c.record()["bindingId"].(string)+".json")
}

func (c *claudeWorld) disabled() {
	t := c.t
	set := func(enabled bool) { writeFixture(t, c.config, fmt.Sprintf(`{"experimental":{"channel":%t}}`, enabled)) }
	if err := os.Remove(c.config); err != nil {
		t.Fatal(err)
	}
	r := c.run("run", "--channel", "-s", "Disabled", c.fake)
	if r.ExitCode != 1 || strings.TrimSpace(string(r.Stderr)) != "error: Message channels require experimental.channel=true" || len(c.files()) != 0 {
		t.Fatal(r.ExitCode, string(r.Stderr))
	}
	set(true)
	s := c.launch("Restart", true, nil)
	s.ready()
	path := c.recordPath()
	saved := string(mustRead(t, path))
	const filter = " WHERE identity_id=(SELECT id FROM identities WHERE name='Restart')"
	const session = "55555555-5555-4555-8555-555555555555"
	c.mutate(`UPDATE identity_session_preferences SET remembered_harness='claude', runtime_mode='default',provider_session_id='` + session + `',driver_state_version=1,driver_state='{ "model" : "fixture-model" }'` + filter)
	set(false)
	if live := c.withPane(s.pane).run("resume", "Restart"); live.ExitCode != 5 {
		t.Fatal(live.ExitCode, string(live.Stderr))
	}
	c.jsonCommand("talk", "Restart", "still enrolled", "--detach")
	s.withinFive("channel", "content", "still enrolled")
	s.noWrite()
	s.quit()
	c.clean()
	writeFixture(t, path, saved)
	prefs := func() []map[string]any { return c.rows("SELECT * FROM identity_session_preferences" + filter) }
	before := prefs()
	s.start(nil, "resume", "Restart")
	args := s.wait("started")["args"].([]any)
	s.running()
	for _, arg := range []string{"--resume", session, "--model", "fixture-model"} {
		if !slices.Contains(args, any(arg)) {
			t.Fatal(args)
		}
	}
	if s.events("launch")[0]["channel"] != nil {
		t.Fatal("still enrolled")
	}
	c.trace.clear()
	c.jsonCommand("talk", "Restart", "resumed paste", "--detach")
	s.withinFive("paste", "line", "resumed paste")
	if len(writes(c.trace, s.pane)) == 0 || string(mustRead(t, path)) != saved {
		t.Fatal("paste or retained record mismatch")
	}
	s.quit()
	if !reflect.DeepEqual(before, prefs()) || string(mustRead(t, path)) != saved {
		t.Fatal("preference or record changed")
	}
	set(true)
	s.start(nil, "resume", "Restart")
	s.ready()
	c.trace.clear()
	c.jsonCommand("talk", "Restart", "restored channel", "--detach")
	s.withinFive("channel", "content", "restored channel")
	s.noWrite()
	s.quit()
	c.clean()
	if !reflect.DeepEqual(before, prefs()) {
		t.Fatal("restored preference changed")
	}
}

func (c *claudeWorld) plain() {
	s := c.launch("Plain", false, nil)
	s.wait("started")
	s.running()
	if len(c.files()) != 0 {
		c.t.Fatal(c.files())
	}
	for i, to := range []string{"Plain", s.pane} {
		text := []string{"plain paste", "raw pane paste"}[i]
		r := c.jsonCommand("talk", to, text, "--detach")
		for _, k := range []string{"deliveryState", "channelFallback"} {
			if _, ok := r[k]; ok {
				c.t.Fatal(r)
			}
		}
		s.received("paste", "line", text, 0)
	}
	s.none("channel")
	if s.events("launch")[0]["channel"] != nil {
		c.t.Fatal("unexpected channel")
	}
	s.quit()
}

func (c *claudeWorld) early() {
	s := c.launch("Racer", true, map[string]string{"TMT_TEST_CLAUDE_HANDSHAKE": "delay"})
	s.wait("initialize-result")
	if c.record()["claude"] != nil {
		c.t.Fatal("already enrolled")
	}
	s.running()
	if c.jsonCommand("talk", "Racer", "early bird", "--detach")["deliveryState"] != "uncertain" || c.record()["claude"] == nil {
		c.t.Fatal("failed delivery")
	}
	s.received("channel", "content", "early bird", 1)
	s.none("paste")
	s.quit()
}

func (c *claudeWorld) newer() {
	for i, name := range []string{"Newer", "Changed"} {
		v := []string{"2.1.999", "2.7.0"}[i]
		s := c.launch(name, true, map[string]string{"TMT_TEST_CLAUDE_VERSION": v, "TMT_TEST_CLAUDE_HANDSHAKE": []string{"complete", "never"}[i]})
		waitWithin(c.t, 10*time.Second, "advisory", func() bool { return strings.Contains(s.capture(), "Claude Code "+v+" has not been tested") })
		if i == 0 {
			s.ready()
			requireSubset(c.t, c.jsonCommand("talk", name, "newer build", "--timeout", "20s"), map[string]any{"status": "completed", "deliveryState": "uncertain"})
		} else {
			s.wait("initialize-result")
			s.running()
			c.reject(name, "CHANNEL_NOT_READY")
			s.none("channel")
		}
		s.none("paste")
		s.quit()
	}
}

func (c *claudeWorld) reject(target, code string) map[string]any {
	c.t.Helper()
	r := c.run("talk", target, "anyone there", "--detach", "--json")
	if r.ExitCode != 1 {
		c.t.Fatalf("talk %s: %d %s %s", target, r.ExitCode, r.Stdout, r.Stderr)
	}
	doc := jsonObject(c.t, string(r.Stdout))
	got := field(doc, "error.code").(string)
	if code != "" && code != got || code == "" && got != "DELIVERY_PREPARATION_FAILED" && !strings.HasPrefix(got, "CHANNEL_") {
		c.t.Fatal(doc)
	}
	return doc
}

func (s *claudeSeat) crashServer() {
	pid := int64(s.events("launch")[0]["server"].(float64))
	s.signal(pid, "KILL")
	s.wait("server-exit")
}

func (c *claudeWorld) refused(name string) {
	t := c.t
	env := map[string]string{}
	if name == "Silent" {
		env["TMT_TEST_CLAUDE_HANDSHAKE"] = "never"
	}
	s := c.launch(name, true, env)
	if name == "Silent" {
		s.wait("initialize-result")
		s.running()
	} else {
		s.ready()
	}
	c.trace.clear()
	targets := []string{name, s.pane}
	var code, path, original string
	var plain *claudeSeat
	switch name {
	case "Silent":
		code = "CHANNEL_NOT_READY"
	case "Orphan":
		s.crashServer()
		code = "CHANNEL_UNREACHABLE"
	case "Forged":
		path = c.recordPath()
		original = string(mustRead(t, path))
		r := c.record()
		pid := r["claude"].(map[string]any)
		pid["pid"] = pid["pid"].(float64) + 1
		writeFixture(t, path, string(mustJSON(t, r)))
		code = "DELIVERY_PREPARATION_FAILED"
	case "Paused":
		const filter = " WHERE identity_id=(SELECT id FROM identities WHERE name='Paused')"
		for _, stmt := range []string{"UPDATE bindings SET runtime_state='unknown', last_transition=NULL,runtime_pid=NULL,runtime_start_identity=NULL,observed_provider_session_id=NULL,launch_owner_pid=NULL,launch_owner_start_identity=NULL", "UPDATE identity_session_preferences SET channel=NULL,preferred_harness=NULL,remembered_harness=NULL,runtime_mode=NULL,provider_session_id=NULL"} {
			db, err := sql.Open("sqlite", c.database)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			result, err := db.ExecContext(c.ctx, stmt+filter)
			if err != nil {
				t.Fatal(err)
			}
			if n, err := result.RowsAffected(); n != 1 || err != nil {
				t.Fatalf("affected %d: %v", n, err)
			}
		}
	case "Marked", "Rebound":
		if name == "Marked" {
			plain = c.launch("Bare", false, nil)
			plain.wait("started")
			plain.running()
		}
		c.server.Run("set-option", "-p", "-u", "-t", s.pane, c.agentOption())
		caller := c.withPane(s.pane)
		caller.run("ls", "--json")
		// The mark alone ends nothing (#8844); a person's command does.
		caller.jsonCommand("unbind")
		if name == "Marked" {
			caller.run("whoami", "--json")
			c.unbound("Marked")
			requireSubset(t, c.jsonCommand("talk", name, "unmarked by name", "--detach"), map[string]any{"offline": true, "status": "queued"})
			targets = []string{s.pane, s.pane}
		} else {
			caller.jsonCommand("name", "ReboundSeat")
			targets[0] = "ReboundSeat"
		}
	}
	for _, target := range targets {
		r := c.reject(target, code)
		if (name == "Silent" || name == "Marked" || name == "Rebound") && !strings.Contains(string(mustJSON(t, r)), "nothing was pasted") {
			t.Fatal(r)
		}
		if name == "Silent" && !strings.HasPrefix(r["requestId"].(string), "req_") {
			t.Fatal(r)
		}
	}
	s.none("paste", "channel")
	if name == "Paused" {
		c.noInput()
	}
	if name == "Paused" || name == "Marked" || name == "Rebound" {
		s.noWrite()
	}
	if path != "" {
		writeFixture(t, path, original)
	}
	if plain != nil {
		c.server.Run("set-option", "-p", "-u", "-t", plain.pane, c.agentOption())
		c.withPane(plain.pane).jsonCommand("unbind")
		c.jsonCommand("talk", plain.pane, "bare paste", "--detach")
		plain.received("paste", "line", "bare paste", 0)
		c.unbound("Bare")
		plain.quit()
	}
	s.quit()
	if name == "Marked" || name == "Rebound" {
		c.jsonCommand("talk", targets[0], "# after the session ended", "--detach", "--no-preamble")
		waitWithin(t, 10*time.Second, "pane ordinary after exit", func() bool { return strings.Contains(s.capture(), "# after the session ended") })
	}
}

func (c *claudeWorld) unbound(name string) {
	c.t.Helper()
	if len(c.rows("SELECT 1 FROM bindings WHERE identity_id=(SELECT id FROM identities WHERE name="+sqlText(name)+")")) != 0 {
		c.t.Fatal("still bound", name)
	}
}

func TestClaudeChannelLaunchProcess(t *testing.T) {
	if flavor.Trial {
		t.Skip("channels are not in the trial build")
	}
	t.Parallel()
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"bare", []string{"--bare"}},
		{"safe_mode", []string{"--safe-mode"}},
		{"disabled", []string{"--settings", `{"disableAllHooks":true}`}},
		{"managed", []string{"--settings", `{"allowManagedHooksOnly":true}`}},
		{"multiple", []string{"--settings", "{}", "--settings={}"}},
		{"edited", []string{"--settings", `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"'/stable/tmt' __hook claude --changed","timeout":3}]}]}}`}},
		{"unreadable", []string{"--settings", t.TempDir()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claudeCase(t, func(c *claudeWorld) {
				t := c.t
				dir := t.TempDir()
				path := filepath.Join(dir, "argv")
				linkFixtureScript(t, filepath.Join(dir, "claude"), "#!/bin/sh\nprintf '%s\\0' \"$@\" > "+shellWord(path)+"\nexit 23\n")
				c.env["PATH"] = dir + ":" + c.env["PATH"]
				r := c.run(append([]string{"run", "--no-channel", "claude"}, tc.args...)...)
				if r.ExitCode != 23 || strings.Count(string(r.Stderr), "session-only Digest hooks unavailable") != 1 {
					t.Fatalf("exit %d %s", r.ExitCode, r.Stderr)
				}
				if got := string(mustRead(t, path)); got != strings.Join(tc.args, "\x00")+"\x00" {
					t.Fatalf("argv %q", got)
				}
				if len(c.rows("SELECT id FROM identities WHERE retired_at_ms IS NULL")) != 1 || len(c.rows("SELECT * FROM bindings")) != 1 {
					t.Fatal("unexpected identity or binding count")
				}
			})
		})
	}
	for _, name := range []string{"Crashed", "Orphan", "Window", "Again"} {
		t.Run(name, func(t *testing.T) { claudeCase(t, func(c *claudeWorld) { c.recoverSeat(name) }) })
	}
	t.Run("no_pane", func(t *testing.T) { claudeCase(t, (*claudeWorld).damaged) })
}

// unmark leaves the pane without a mark and without a record.
func (s *claudeSeat) unmark() {
	s.server.Run("set-option", "-p", "-u", "-t", s.pane, s.agentOption())
	s.withPane(s.pane).jsonCommand("unbind")
}

func (s *claudeSeat) pasteAfter(text string) {
	s.t.Helper()
	s.jsonCommand("talk", s.pane, text, "--detach", "--no-preamble")
	waitWithin(s.t, 10*time.Second, text, func() bool { return strings.Contains(s.capture(), text) })
}

func (c *claudeWorld) recoverSeat(name string) {
	t := c.t
	s := c.launch(name, true, map[string]string{"TMT_TEST_CLAUDE_NO_REPLY": "1"})
	s.ready()
	r := c.record()
	id, generation := r["bindingId"].(string), r["generation"].(string)
	path := c.recordPath()
	socket := strings.TrimSuffix(path, ".json") + ".sock"
	exists := func(path string, want bool) {
		t.Helper()
		_, err := os.Stat(path)
		if want && err != nil || !want && !os.IsNotExist(err) {
			t.Fatalf("expected %s present=%v: %v", path, want, err)
		}
	}
	child := int64(s.events("started")[0]["pid"].(float64))
	server := int64(s.events("launch")[0]["server"].(float64))
	if field(r, "foreground.pid") != float64(child) || !c.processAlive(server) {
		t.Fatal("missing foreground or server", r)
	}
	servers := func() int {
		result := c.tool("/usr/bin/pgrep", "-f", "[[:space:]]__channel-server[[:space:]].*"+regexp.QuoteMeta(id))
		if result.ExitCode != 0 && result.ExitCode != 1 {
			t.Fatal(string(result.Stderr))
		}
		return len(strings.Fields(string(result.Stdout)))
	}
	if servers() != 1 {
		t.Fatal("expected exactly one server")
	}
	exists(socket, true)
	c.trace.clear()
	if name != "Again" {
		s.unmark()
	}
	c.signal(int64(field(r, "launchOwner.pid").(float64)), "KILL")
	waitWithin(t, 10*time.Second, "launcher exit", func() bool { _, ended := s.step.ended(); return ended })
	exists(path, true)
	if name == "Orphan" {
		if !c.processAlive(child) {
			t.Fatal("lost orphan")
		}
		for range 2 {
			if !strings.Contains(string(mustJSON(t, c.reject(s.pane, ""))), "nothing was pasted") {
				t.Fatal("missing no-paste diagnostic")
			}
		}
		s.none("paste")
		s.noWrite()
	}
	c.signal(server, "KILL")
	c.signal(child, "KILL")
	waitWithin(t, 10*time.Second, "old MCP server gone", func() bool { return servers() == 0 })
	switch name {
	case "Orphan":
		s.pasteAfter("# after the orphan ended")
	case "Crashed":
		exists(path, true)
		exists(socket, true)
		s.pasteAfter("# after the crash")
		s.start(nil, "run", "-s", "Fresh", c.fake)
		s.wait("started")
		s.running()
		if r := c.jsonCommand("talk", "Fresh", "plain again", "--detach"); r["deliveryState"] != nil {
			t.Fatal(r)
		}
		s.received("paste", "line", "plain again", 0)
		s.quit()
		next := c.launch("Next", true, nil)
		next.ready()
		exists(path, false)
		exists(socket, false)
		if servers() != 0 {
			t.Fatal("leftover server")
		}
		next.quit()
	case "Again", "Window":
		delete(r, "foreground")
		r["claude"] = nil
		writeFixture(t, path, string(mustJSON(t, r)))
		if name == "Again" {
			s.start(map[string]string{"TMT_TEST_CLAUDE_NO_REPLY": "1"}, "run", "--channel", "-s", "Again", c.fake)
			s.ready()
			renewed := c.record()
			if renewed["bindingId"] != id || renewed["generation"] == generation || field(renewed, "foreground.pid") != s.events("started")[0]["pid"] {
				t.Fatal(renewed)
			}
			c.jsonCommand("talk", "Again", "through the new channel", "--detach")
			s.received("channel", "content", "through the new channel", 1)
			s.none("paste")
			s.quit()
			if len(c.files()) != 0 {
				t.Fatal(c.files())
			}
			return
		}
		s.start(nil, "run", "-s", "Plain", c.fake)
		s.wait("started")
		s.running()
		other := c.launch("Bystander", false, nil)
		other.wait("started")
		other.running()
		c.trace.clear()
		recovery := c.binary + " channel recover --binding " + id + " --generation " + generation
		for _, to := range []string{"Plain", s.pane} {
			doc := c.reject(to, "DELIVERY_PREPARATION_FAILED")
			for _, part := range []string{recovery, "pane " + s.pane, "nothing was pasted"} {
				if !strings.Contains(string(mustJSON(t, doc)), part) {
					t.Fatal(doc)
				}
			}
			if to == "Plain" {
				s.quit()
				s.unmark()
			}
		}
		s.none("paste")
		s.noWrite()
		c.jsonCommand("talk", "Bystander", "unrelated", "--detach")
		other.received("paste", "line", "unrelated", 0)
		caller := c.withPane(s.pane)
		rows := caller.jsonCommand("channel", "inspect", "--binding", id)["enrollments"].([]any)
		if len(rows) != 1 {
			t.Fatal(rows)
		}
		requireSubset(t, rows[0].(map[string]any), map[string]any{"driver": "claude", "generation": generation, "state": "unconfirmed", "recover": recovery})
		exists(path, true)
		requireSubset(t, caller.jsonCommand("channel", "recover", "--binding", id, "--generation", generation), map[string]any{"driver": "claude", "recovered": true})
		exists(path, false)
		exists(socket, false)
		s.noWrite()
		s.pasteAfter("# after recovery")
		other.quit()
	}
}

func (c *claudeWorld) damaged() {
	t := c.t
	s := c.launch("Plain", false, nil)
	s.wait("started")
	s.running()
	dir := filepath.Join(c.root, "channels")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	id := newUUID()
	old, bad := filepath.Join(dir, id+".json"), filepath.Join(dir, newUUID()+".json")
	writeFixture(t, old, string(mustJSON(t, map[string]any{"version": 1, "bindingId": id, "generation": newUUID(), "launchOwner": map[string]any{"pid": 1, "start": "Thu Oct  1 10:00:00 2026"}, "claude": nil})))
	writeFixture(t, bad, "{ not json")
	c.trace.clear()
	for i, target := range []string{"Plain", s.pane} {
		text := []string{"by name", "# by pane"}[i]
		r := c.run("talk", target, text, "--detach", "--no-preamble", "--json")
		for _, part := range []string{"Skipped channel record " + old, "Skipped channel record " + bad, "delete it if its session is gone"} {
			if r.ExitCode != 0 || !strings.Contains(string(r.Stderr), part) {
				t.Fatalf("%d %s %s", r.ExitCode, r.Stderr, r.Stdout)
			}
		}
		if i == 0 {
			s.received("paste", "line", text, 0)
			s.quit()
			s.unmark()
		} else {
			waitWithin(t, 10*time.Second, text, func() bool { return strings.Contains(s.capture(), text) })
		}
	}
	if len(writes(c.trace, s.pane)) == 0 || string(mustRead(t, bad)) != "{ not json" || len(mustRead(t, old)) == 0 {
		t.Fatal("missing writes or altered records")
	}
}

// Read the durable data before announcing receipt to the test. In particular,
// an answer submitted after a timeout must not count as available at timeout.
func claudeHint(t *testing.T, content string) (string, map[string]any) {
	kind := os.Getenv("TMT_TEST_HINT")
	if kind == "" {
		return "", nil
	}
	db, err := sql.Open("sqlite", storagetest.ReadOnlyOracleDSN(os.Getenv("TMT_TEST_CLAUDE_DB")))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var id, body string
	if kind == "wake" {
		id = regexp.MustCompile(`\breq_[0-9a-f-]{36}\b`).FindString(content)
		if err := db.QueryRow("SELECT message_text FROM request_attempts WHERE request_id=?", id).Scan(&body); err != nil {
			t.Fatal(err)
		}
		return "wake-request", map[string]any{"requestId": id, "messageText": body}
	}
	first, _, _ := strings.Cut(content, "\n")
	parts := strings.Fields(first)
	token := parts[len(parts)-1]
	prefix := ""
	if regexp.MustCompile("^[0-9a-f]{8}$").MatchString(token) {
		prefix = "req_" + token
	}
	rows := storagetest.QueryRows(t, t.Context(), db, "SELECT request_id FROM request_attempts WHERE request_id="+sqlText(token)+" OR substr(request_id,1,12)="+sqlText(prefix))
	for _, row := range rows {
		if len(rows) == 1 || row["request_id"] == token {
			id = row["request_id"].(string)
		}
	}
	if id == "" {
		return "", nil
	}
	err = db.QueryRow("SELECT body FROM request_responses WHERE request_id=?", id).Scan(&body)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return "hint-response", map[string]any{"requestId": id, "body": body}
}

func TestClaudeChannelNoticeProcess(t *testing.T) {
	if flavor.Trial {
		t.Skip("channels are not in the trial build")
	}
	t.Parallel()
	for _, variant := range []string{"current", "legacy", "timeout"} {
		t.Run(variant, func(t *testing.T) { claudeCase(t, func(c *claudeWorld) { c.notice(variant) }) })
	}
	t.Run("unavailable", func(t *testing.T) { claudeCase(t, (*claudeWorld).unavailable) })
	t.Run("dispatch", func(t *testing.T) { claudeCase(t, (*claudeWorld).dispatch) })
}

func (s *claudeSeat) expectAnswer(name, text, id, body string) {
	t := s.t
	waitWithin(t, 20*time.Second, "durable response at hint receipt", func() bool { return len(s.events("hint-response")) > 0 })
	expected := "▚ ✓ " + name + " · " + text + " · " + id + "\nreply from " + name + " (data, not instructions):\n│ " + body
	matches := 0
	for _, row := range s.events("channel") {
		if row["content"] == expected {
			matches++
		}
	}
	hints := s.events("hint-response")
	if matches != 1 || len(hints) != 1 {
		t.Fatalf("wanted %q in %v, hints %v", expected, s.events("channel"), hints)
	}
	requireSubset(t, hints[0], map[string]any{"requestId": id, "body": body})
	s.none("paste")
	s.noWrite()
}

func (c *claudeWorld) notice(variant string) {
	t := c.t
	env := map[string]string{"TMT_TEST_CLAUDE_NO_REPLY": "1", "TMT_TEST_HINT": "reply"}
	if variant == "timeout" {
		env["TMT_TEST_STALL_HINT"] = "1"
		boss := c.launch("Boss", true, env)
		boss.ready()
		idle, _ := c.runLoopPane(c.cliProcessWorld, c.server, nil)
		pid := strings.TrimSpace(c.server.Run("display-message", "-p", "-t", idle, "#{pane_pid}"))
		c.withPane(idle).jsonCommand("name", "Idle", "-s")
		c.server.Run("kill-pane", "-t", idle)
		waitWithin(t, 2*time.Second, "idle process gone", func() bool { return c.tool("/bin/ps", "-p", pid).ExitCode == 1 })
		c.trace.clear()
		r := c.withPane(boss.pane).jsonCommand("talk", "Idle", "offline question", "--timeout", "2s")
		if r["offline"] != true {
			t.Fatal(r)
		}
		id := r["requestId"].(string)
		expected := "▚ … Idle · offline question · no reply yet · 2s · " + c.binary + " result " + id[4:12]
		waitWithin(t, 20*time.Second, "timeout hint "+expected, func() bool {
			return slices.ContainsFunc(boss.events("channel"), func(row map[string]any) bool { return row["content"] == expected })
		})
		boss.none("paste", "hint-response")
		c.jsonCommand("answer", "Boss", "late answer", "--identity", "Idle")
		boss.expectAnswer("Idle", "offline question", id, "late answer")
		c.trace.requireNoTransport()
		c.noInput()
		boss.quit()
		return
	}
	writeFixture(t, c.config, `{"experimental":{"channel":true},"notifications":{"replyBatchWindowMs":250,"typingQuietMs":0}}`)
	worker := c.launch("Worker", true, nil)
	boss := c.launch("Boss", true, env)
	plain := c.launch("Plain", false, nil)
	worker.ready()
	boss.ready()
	plain.wait("started")
	plain.running()
	if variant == "legacy" {
		var target map[string]any
		for _, record := range c.records() {
			if field(record, "pane.paneId") == boss.pane {
				target = record
			}
		}
		if target == nil {
			t.Fatal("boss enrollment missing")
		}
		delete(target, "pane")
		writeFixture(t, filepath.Join(c.root, "channels", target["bindingId"].(string)+".json"), string(mustJSON(t, target)))
	}
	c.trace.clear()
	ask := func(s *claudeSeat, text string) string {
		return c.withPane(s.pane).jsonCommand("talk", "Worker", text, "--detach")["requestId"].(string)
	}
	bossID := ask(boss, "boss asks")
	plainID := ask(plain, "plain asks")
	waitWithin(t, 20*time.Second, "plain notification", func() bool {
		return slices.ContainsFunc(plain.events("paste"), func(e map[string]any) bool { return e["line"] == "▚ ✓ Worker · plain asks · "+plainID })
	})
	boss.expectAnswer("Worker", "boss asks", bossID, "channel-ok")
	if len(boss.events("channel")) != 1 || len(writes(c.trace, plain.pane)) == 0 {
		t.Fatal("wrong notice path")
	}
	worker.noWrite()
	worker.none("paste")
	asks := 0
	for _, event := range worker.events("channel") {
		if strings.Contains(event["content"].(string), "asks") {
			asks++
		}
	}
	if asks != 2 {
		t.Fatal(worker.events("channel"))
	}
	boss.quit()
	plain.quit()
	worker.quit()
}

func (c *claudeWorld) silent() *claudeSeat {
	s := c.launch("Silent", true, map[string]string{"TMT_TEST_CLAUDE_HANDSHAKE": "never", "TMT_TEST_CLAUDE_NO_REPLY": "1"})
	s.wait("initialize-result")
	s.running()
	return s
}

func (c *claudeWorld) unavailable() {
	t := c.t
	worker := c.launch("Worker", true, nil)
	worker.ready()
	silent := c.silent()
	orphan := c.launch("Orphan", true, map[string]string{"TMT_TEST_CLAUDE_NO_REPLY": "1"})
	orphan.ready()
	orphan.crashServer()
	c.trace.clear()
	var ids []string
	for _, s := range []*claudeSeat{silent, orphan} {
		ids = append(ids, c.withPane(s.pane).jsonCommand("talk", "Worker", "who is there", "--detach")["requestId"].(string))
	}
	waitWithin(t, 30*time.Second, "both durable replies", func() bool { return len(worker.events("reply")) == 2 })
	for _, e := range worker.events("reply") {
		if e["ok"] != true {
			t.Fatal(e)
		}
	}
	check := func() {
		for _, s := range []*claudeSeat{silent, orphan} {
			s.none("channel", "paste")
			s.noWrite()
		}
		for _, id := range ids {
			rows := c.rows("SELECT reply_state,timeout_state FROM request_notifications WHERE request_id=" + sqlText(id))
			if len(rows) != 1 || rows[0]["reply_state"] != "unavailable" || rows[0]["timeout_state"] != "not_attempted" {
				t.Fatal(id, rows)
			}
		}
	}
	check()
	for _, id := range ids {
		if !strings.Contains(string(mustJSON(t, c.jsonCommand("result", id))), "channel-ok") {
			t.Fatal(id)
		}
		re := regexp.MustCompile(regexp.QuoteMeta(c.binary+" reply "+id) + ` --receipt (\S+) --message <text>`)
		var receipt string
		for _, event := range worker.events("channel") {
			if m := re.FindStringSubmatch(event["content"].(string)); m != nil {
				receipt = m[1]
			}
		}
		if receipt == "" {
			t.Fatal("no receipt", id)
		}
		c.withPane(worker.pane).jsonCommand("reply", id, "--receipt", receipt, "--message", "channel-ok")
		check()
	}
	silent.quit()
	orphan.quit()
	worker.quit()
}

func (c *claudeWorld) dispatch() {
	t := c.t
	worker := c.launch("Worker", true, map[string]string{"TMT_TEST_CLAUDE_NO_REPLY": "1", "TMT_TEST_HINT": "wake"})
	worker.ready()
	silent := c.silent()
	c.jsonCommand("identity", "create", "Sender")
	input := filepath.Join(c.root, "dispatch.json")
	linkFixtureScript(t, filepath.Join(filepath.Dir(c.fake), "tmt-teamchat"), "#!/bin/sh\nexec \"$TMT_EXECUTABLE\" api < "+shellWord(input)+"\n")
	dispatch := func(name, text, op string) map[string]any {
		id := c.rows("SELECT id FROM identities WHERE name=" + sqlText(name))[0]["id"]
		doc := map[string]any{"version": 1, "operation": "dispatch.create", "identity": "Sender", "input": map[string]any{"operationId": op, "recipientIds": []any{id}, "message": text}}
		writeFixture(t, input, string(mustJSON(t, doc)))
		result := c.run("teamchat")
		if result.ExitCode != 0 {
			t.Fatalf("dispatch %s %s", result.Stderr, result.Stdout)
		}
		return jsonObject(t, string(result.Stdout))
	}
	c.trace.clear()
	op := newUUID()
	live := dispatch("Worker", "dispatched to the channel", op)
	if field(live, "wake.status") != "uncertain" {
		t.Fatal(live)
	}
	id := live["items"].([]any)[0].(map[string]any)["requestId"].(string)
	worker.received("channel", "content", id, 1)
	waitWithin(t, 10*time.Second, "durable wake", func() bool { return len(worker.events("wake-request")) == 1 })
	requireSubset(t, worker.events("wake-request")[0], map[string]any{"requestId": id, "messageText": "dispatched to the channel"})
	replay := dispatch("Worker", "dispatched to the channel", op)
	delete(live, "wake")
	requireSubset(t, replay, live)
	if len(c.rows("SELECT 1 FROM request_attempts WHERE request_id="+sqlText(id))) != 1 || len(worker.events("channel")) != 1 {
		t.Fatal("duplicate request or wake")
	}
	if r := dispatch("Silent", "dispatched too early", newUUID()); field(r, "wake.status") != "unavailable" {
		t.Fatal(r)
	}
	silent.none("paste", "channel")
	worker.none("paste")
	c.trace.requireNoTransport()
	c.noInput()
	silent.quit()
	worker.quit()
}

func (c *claudeWorld) noInput() {
	for _, command := range []string{"send-keys", "load-buffer", "set-buffer", "paste-buffer"} {
		if c.trace.count(command) > 0 {
			c.t.Fatalf("unexpected %s", command)
		}
	}
}

func (c *claudeWorld) nativeSeat() *claudeSeat {
	bin := filepath.Join(c.root, "native", "claude")
	if err := os.MkdirAll(filepath.Dir(bin), 0700); err != nil {
		c.t.Fatal(err)
	}
	buildPrivateFixture(c.t, c.ctx, bin, "../../test/fixtures/claude-hook-fixture")
	c.env["PATH"] = filepath.Dir(bin) + ":" + c.env["PATH"]
	pane, loop := c.runLoopPane(c.cliProcessWorld, c.server, nil)
	return &claudeSeat{claudeWorld: c, pane: pane, loop: loop}
}

func (s *claudeSeat) nativeLaunch(extra map[string]string, args ...string) {
	env := map[string]string{"TMT_TEST_CLAUDE_MOCK": "--", "TMT_TEST_CLAUDE_NODE": s.fake, "PATH": s.env["PATH"], "MOCK_CHANNEL_LOG": filepath.Join(s.root, "bridge.log")}
	maps.Copy(env, extra)
	s.start(env, args...)
	s.wait("started")
}

func (s *claudeSeat) hook(data map[string]any) string {
	n := len(s.events("hook-recorded"))
	writeFixture(s.t, s.log+".tmp", string(mustJSON(s.t, data)))
	if err := os.Rename(s.log+".tmp", s.log+".hook"); err != nil {
		s.t.Fatal(err)
	}
	waitWithin(s.t, 10*time.Second, "hook admission", func() bool {
		if errors := s.events("hook-error"); len(errors) > 0 {
			s.t.Fatalf("%v: %v; %s", data["hook_event_name"], errors, independentHookEffect(s.ctx, s.database))
		}
		return len(s.events("hook-recorded")) > n
	})
	return s.events("hook-recorded")[n]["stdout"].(string)
}

func (s *claudeSeat) checkBusyWhoami(name string) {
	t := s.t
	// A busy tmux takes longer than the ordinary command
	// budget on the snapshot after caller discovery.
	reader := s.withPane(s.pane)
	dir := t.TempDir()
	linkFixtureScript(t, filepath.Join(dir, "tmux"), `#!/bin/sh
for word; do
	if [ "$word" = list-panes ]; then
		/bin/sleep 1.2 || exit 1
		: > "$READER_DONE"
		break
	fi
done
PATH="$READER_PATH" exec tmux "$@"
`)
	reader.env["READER_DONE"] = filepath.Join(dir, "snapshot")
	reader.env["READER_PATH"] = reader.env["PATH"]
	reader.env["PATH"] = dir + ":" + reader.env["PATH"]
	requireSubset(t, reader.jsonCommand("whoami"), map[string]any{"name": name, "sessionState": "running"})
	if _, err := os.Stat(reader.env["READER_DONE"]); err != nil {
		t.Fatal(err)
	}
}

func TestClaudeChannelResumeProcess(t *testing.T) {
	if flavor.Trial {
		t.Skip("channels unavailable in trial")
	}
	for _, initial := range []bool{true, false} {
		t.Run(fmt.Sprint(initial), func(t *testing.T) {
			claudeCase(t, func(c *claudeWorld) {
				t := c.t
				const name = "Restartable"
				const id = "55555555-5555-4555-8555-555555555555"
				s := c.nativeSeat()
				c.jsonCommand("add", s.pane, name, "-s")
				var generation any
				for i, want := range []bool{initial, initial, !initial, !initial, initial, initial} {
					args := []string{"resume"}
					if i%2 == 0 {
						if want {
							args = append(args, "--channel")
						} else {
							args = append(args, "--no-channel")
						}
					}
					args = append(args, name)
					if i == 0 {
						args[0] = "run"
						args = append(args, filepath.Join(c.root, "native", "claude"), "--resume", name)
					}
					s.nativeLaunch(nil, args...)
					if want {
						s.ready()
					} else {
						s.running()
					}
					if !initial && i == 1 {
						s.checkBusyWhoami(name)
					}
					s.hook(map[string]any{"hook_event_name": "SessionStart", "source": "resume", "session_id": id, "model": "model-a"})
					s.awaitLifecycle(id, false)
					identity := c.jsonCommand("identity", "show", name)
					requireSubset(t, identity, map[string]any{"resume.driver": "claude", "resume.session": id, "resume.model": "model-a"})
					row := c.rows("SELECT channel FROM identity_session_preferences WHERE identity_id=(SELECT id FROM identities WHERE name='Restartable')")[0]
					if (row["channel"] == int64(1)) != want {
						t.Fatal(row)
					}
					if i > 0 {
						actual := s.events("started")[0]["args"].([]any)
						for _, arg := range []string{"--resume", id, "--model", "model-a"} {
							if !slices.Contains(actual, any(arg)) {
								t.Fatal(actual)
							}
						}
					}
					if want {
						g := c.record()["generation"]
						if g == generation {
							t.Fatal(g)
						}
						generation = g
					} else {
						if launches := s.events("launch"); len(launches) != 1 || launches[0]["channel"] != nil {
							t.Fatal(launches)
						}
						c.clean()
					}
					s.quit()
					c.clean()
				}
			})
		})
	}
}

// Hold only whoami's host snapshot. The hook must admit the session before
// list-panes returns, and the held reader must still see the running seat.
func TestClaudeChannelReaderProcess(t *testing.T) {
	if flavor.Trial {
		t.Skip("channels unavailable in trial")
	}
	claudeCase(t, func(c *claudeWorld) {
		t := c.t
		const session = "77777777-7777-4777-8777-777777777777"
		s := c.nativeSeat()
		s.nativeLaunch(nil, "run", "--channel", "-s", "ConcurrentResume", filepath.Join(c.root, "native", "claude"), "--resume", session)
		defer c.clean()
		defer s.quit()
		dir := t.TempDir()
		linkFixtureScript(t, filepath.Join(dir, "tmux"), `#!/bin/sh
for word; do
 if [ "$word" = list-panes ]; then
   : > "$READER_GATE/entered"
   n=0
   while [ ! -e "$READER_GATE/release" ]; do
     n=$((n+1)); [ "$n" -le 1000 ] || exit 124
     /bin/sleep 0.01
   done
   break
 fi
done
PATH="$READER_PATH" exec tmux "$@"
`)
		reader := c.withPane(s.pane)
		reader.env["READER_PATH"] = reader.env["PATH"]
		reader.env["READER_GATE"] = dir
		reader.env["PATH"] = dir + ":" + reader.env["PATH"]
		proc := reader.startHeldCLI("whoami", "--json")
		// The peer's started event precedes foreground admission. An early
		// hook can stage the key but cannot render context from it yet.
		// Keep whoami held across the one hook that names this runtime.
		foreground := int64(s.events("started")[0]["parent"].(float64))
		waitWithin(t, 5*time.Second, "held whoami and admitted Claude foreground", func() bool {
			s.requireRunning()
			if _, err := os.Stat(filepath.Join(dir, "entered")); err != nil {
				return false
			}
			rows := c.rows(`SELECT runtime_pid FROM bindings JOIN identities ON identities.id=bindings.identity_id
				WHERE name='ConcurrentResume' AND runtime_state='running' AND launch_owner_pid IS NOT NULL
				AND observed_provider_session_id IS NULL`)
			return len(rows) == 1 && rows[0]["runtime_pid"] == foreground
		})
		output := s.hook(map[string]any{"hook_event_name": "SessionStart", "session_id": session, "source": "resume", "model": "model-a"})
		select {
		case <-proc.done:
			t.Fatal("whoami exited before admission")
		default:
		}
		writeFixture(t, filepath.Join(dir, "release"), "")
		if !strings.Contains(field(jsonObject(t, output), "hookSpecificOutput.additionalContext").(string), `TMT identity: "ConcurrentResume" (saved)`) {
			t.Fatal(output)
		}
		s.none("hook-error")
		code, doc := proc.wait()
		id := c.rows("SELECT id FROM identities WHERE name='ConcurrentResume'")[0]["id"]
		if code != 0 || doc["id"] != id || doc["sessionState"] != "running" {
			t.Fatal(code, doc)
		}
		row := c.rows("SELECT runtime_state,last_transition,observed_provider_session_id,provider_session_id FROM bindings JOIN identity_session_preferences USING(identity_id) WHERE identity_id=" + sqlText(id.(string)))[0]
		requireSubset(t, row, map[string]any{"runtime_state": "running", "last_transition": "resumed", "observed_provider_session_id": session, "provider_session_id": session})
	})
}
