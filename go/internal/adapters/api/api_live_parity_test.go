//go:build darwin || linux

package api

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// liveAPIWorld is CLI-30 batch 2's live host: each runtime gets its own
// private tmux server (tmuxtest: an asserted private -S socket, no inherited
// TMUX, ended by its own cleanup) with one shell pane named as a member, and
// its own state root. API calls run outside the pane, as an extension does.
type liveAPIWorld struct {
	t        *testing.T
	ctx      context.Context
	rt       apiRuntime
	root     string
	sandbox  string
	server   *tmuxtest.Server
	pane     string
	inPane   []string
	outside  []string
	memberID string
}

// forEachLiveAPIRuntimeBinaries builds the private Go Core once and runs
// test for it and, with TMT_GO_PARITY_NATIVE, for native.
func forEachLiveAPIRuntimeBinaries(t *testing.T, test func(t *testing.T, rt apiRuntime)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	t.Cleanup(cancel)
	core := filepath.Join(t.TempDir(), flavor.Binary)
	var flags []string
	if flavor.NativeCompatible {
		flags = append(flags, "-tags=nativecompat")
	}
	if err := clitest.LinkBuild(ctx, core, "../../../cmd/tmt", flags...); err != nil {
		t.Fatal(err)
	}
	for _, rt := range []apiRuntime{
		{"go", core, flavor.EnvHome, home.DatabaseName},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME", "tmt.db"},
	} {
		t.Run(rt.name, func(t *testing.T) {
			if rt.executable == "" {
				t.Skip("set TMT_GO_PARITY_NATIVE to a rebuilt native tmt")
			}
			test(t, rt)
		})
	}
}

func forEachLiveAPIRuntime(t *testing.T, test func(t *testing.T, w *liveAPIWorld)) {
	t.Helper()
	forEachLiveAPIRuntimeBinaries(t, func(t *testing.T, rt apiRuntime) {
		ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
		t.Cleanup(cancel)
		// Terminal sockets sit at <root>/pty/term_<32 hex>.sock, so the
		// sandbox is short (unix socket paths are length-limited); tmux
		// and process cwds report physical paths.
		short, err := os.MkdirTemp("/tmp", "tmtapi-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(short) })
		sandbox, err := filepath.EvalSymlinks(short)
		if err != nil {
			t.Fatal(err)
		}
		root := filepath.Join(sandbox, "state")
		homeDir := filepath.Join(sandbox, "home")
		if err := os.Mkdir(homeDir, 0o700); err != nil {
			t.Fatal(err)
		}
		server := tmuxtest.Start(t)
		paneEnv, err := providerblock.Guard(tmuxtest.SystemPath)
		if err != nil {
			t.Fatal(err)
		}
		server.Run("new-session", "-d", "-s", "live", "-c", sandbox, "-e", "PATH="+paneEnv)
		pane := strings.TrimSpace(server.Run("display-message", "-p", "-t", "live:0.0", "#{pane_id}"))
		serverPID := strings.TrimSpace(server.Run("display-message", "-p", "#{pid}"))
		if socket := strings.TrimSpace(server.Run("display-message", "-p", "#{socket_path}")); socket != server.Socket {
			t.Fatalf("private server socket %q, want %q", socket, server.Socket)
		}
		session := strings.TrimPrefix(strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{session_id}")), "$")
		outside := append(tmuxtest.GuardEnv(), "HOME="+homeDir, "XDG_CONFIG_HOME="+filepath.Join(sandbox, "config"),
			rt.homeKey+"="+root, "PATH="+clitest.ToolPath, "SHELL=/bin/sh", "TMT_AGENT=1")
		w := &liveAPIWorld{t: t, ctx: ctx, rt: rt, root: root, sandbox: sandbox, server: server, pane: pane,
			outside: outside, inPane: append(slices.Clone(outside), "TMUX="+server.Socket+","+serverPID+","+session, "TMUX_PANE="+pane)}
		var bound struct{ ID string }
		res := w.run(w.inPane, nil, "name", "Peer", "--json")
		if res.ExitCode != 0 || json.Unmarshal(res.Stdout, &bound) != nil || bound.ID == "" {
			t.Fatalf("name Peer = %d %s %s", res.ExitCode, res.Stdout, res.Stderr)
		}
		w.memberID = bound.ID
		test(t, w)
	})
}

func (w *liveAPIWorld) run(env []string, stdin []byte, args ...string) ports.Bounded {
	w.t.Helper()
	res, err := clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: w.rt.executable, Args: args, Dir: w.sandbox,
		Env: env, Stdin: stdin, Timeout: 20 * time.Second, MaxOut: 4 << 20})
	if err != nil {
		w.t.Fatalf("%v: %v", args, err)
	}
	return res
}

// api sends one envelope from outside the pane and returns its exit code
// and stdout, with stderr required empty on success.
func (w *liveAPIWorld) api(operation, input string) (int, string) {
	w.t.Helper()
	res := w.run(w.outside, []byte(`{"version":1,"operation":"`+operation+`","input":`+input+`}`), "api")
	return res.ExitCode, strings.TrimSpace(string(res.Stdout)) + "|" + string(res.Stderr)
}

// shellPrompt is a terminal.read text whose last drawn line ends in the
// prompt; the read trims the space after it.
var shellPrompt = regexp.MustCompile(`"text":"[^"]*\$(\\n)*"`)

// waitTerminalPrompt waits for a new terminal's first prompt, the sign that
// its login shell finished its startup files. "busy":false in terminal.list
// is not that sign: each program /etc/profile runs takes the foreground for
// a moment, so a list between two of them reads idle, and a line sent during
// the next is refused as TERMINAL_BUSY.
func (w *liveAPIWorld) waitTerminalPrompt(terminal string) {
	w.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		_, answer := w.api("terminal.read", `{"terminalId":"`+terminal+`"}`)
		if shellPrompt.MatchString(answer) {
			return
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("%s terminal %s never drew its prompt: %s", w.rt.name, terminal, answer)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// closeAll force-closes every terminal the member still lists, so no
// supervisor outlives its runtime's subtest.
func (w *liveAPIWorld) closeAll() {
	w.t.Helper()
	// t.Context is cancelled before cleanups run; this cleanup is bounded on
	// its own.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(w.ctx), 30*time.Second)
	defer cancel()
	w.ctx = ctx
	_, answer := w.api("terminal.list", `{"identityId":"`+w.memberID+`"}`)
	for _, id := range liveTerminalID.FindAllString(answer, -1) {
		w.api("terminal.close", `{"terminalId":"`+id+`","force":true}`)
	}
}

var liveTerminalID = regexp.MustCompile(`term_[0-9a-f]{32}`)

// TestAPIMemberTerminalsMatchNativeBytes is CLI-30 batch 2, slice 2: a live
// tmux member's extra terminals through terminal.list (single and batch),
// terminal.open, terminal.stream and terminal.close, in order on one world.
// Only ids, the state root, process ids and start tokens, and times are
// normalized.
func TestAPIMemberTerminalsMatchNativeBytes(t *testing.T) {
	t.Parallel()
	unknown := randomUUID(t)
	clock := regexp.MustCompile(`("[a-zA-Z]*(Ms|At)"):\d+`)
	pid := regexp.MustCompile(`"pid":\d+`)
	start := regexp.MustCompile(`"start":"[^"]*"`)
	answers := map[string][]string{}
	forEachLiveAPIRuntime(t, func(t *testing.T, w *liveAPIWorld) {
		t.Cleanup(w.closeAll)
		var terminals []string
		normalize := func(text string) string {
			for _, id := range liveTerminalID.FindAllString(text, -1) {
				if !slices.Contains(terminals, id) {
					terminals = append(terminals, id)
				}
			}
			for i, id := range terminals {
				text = strings.ReplaceAll(text, id, fmt.Sprintf("<terminal-%d>", i+1))
			}
			text = strings.NewReplacer(w.root, "<root>", w.sandbox, "<sandbox>", w.memberID, "<member>",
				unknown, "<id>").Replace(text)
			text = start.ReplaceAllString(pid.ReplaceAllString(text, `"pid":0`), `"start":"<start>"`)
			return clock.ReplaceAllString(text, `$1:0`)
		}
		member := `{"identityId":"` + w.memberID + `"}`
		var got []string
		call := func(operation, input string) string {
			status, answer := w.api(operation, input)
			line := fmt.Sprintf("%s %s -> %d %s", operation, normalize(input), status, normalize(answer))
			got = append(got, line)
			return answer
		}
		call("terminal.list", member)
		opened := call("terminal.open", member)
		first := liveTerminalID.FindString(opened)
		if first == "" {
			t.Fatalf("%s terminal.open answered no terminal: %s", w.rt.name, opened)
		}
		call("terminal.list", member)
		call("terminal.list", `{"identityIds":["`+unknown+`","`+w.memberID+`"]}`)
		call("terminal.stream", member)
		call("terminal.open", `{"identityId":"`+unknown+`"}`)
		call("terminal.close", `{"terminalId":"`+first+`"}`)
		call("terminal.close", `{"terminalId":"`+first+`"}`)
		call("terminal.list", member)
		call("terminal.close", `{"terminalId":"term_`+strings.Repeat("0", 32)+`","force":true}`)
		answers[w.rt.name] = got
	})
	for _, line := range answers["go"] {
		t.Logf("go: %s", line)
	}
	native, ok := answers["native"]
	if !ok {
		return
	}
	for i, goAnswer := range answers["go"] {
		if goAnswer != native[i] {
			t.Errorf("live terminal answer differs\n    go: %s\nnative: %s", goAnswer, native[i])
		}
	}
}

// TestAPIMemberTerminalCommandsMatchNativeBytes is CLI-30 batch 2, slice 3,
// for what one `tmt api` envelope reaches: terminal.run in a member's open
// terminal (after its shell is idle), terminal.command.target, the framed
// session terminal.command.run and keep require, terminal.saved.* misses,
// and terminal.resume and terminal.relaunch on a tmux member. Only ids, the
// state root, process tokens and times are normalized.
func TestAPIMemberTerminalCommandsMatchNativeBytes(t *testing.T) {
	t.Parallel()
	unknown := randomUUID(t)
	clock := regexp.MustCompile(`("[a-zA-Z]*(Ms|At)"):\d+`)
	incarnation := regexp.MustCompile(`"paneIncarnation":"[^"]*"`)
	bindingID := regexp.MustCompile(`"bindingId":"[^"]*"`)
	answers := map[string][]string{}
	forEachLiveAPIRuntime(t, func(t *testing.T, w *liveAPIWorld) {
		t.Cleanup(w.closeAll)
		var terminals []string
		normalize := func(text string) string {
			for _, id := range liveTerminalID.FindAllString(text, -1) {
				if !slices.Contains(terminals, id) {
					terminals = append(terminals, id)
				}
			}
			for i, id := range terminals {
				text = strings.ReplaceAll(text, id, fmt.Sprintf("<terminal-%d>", i+1))
			}
			text = strings.NewReplacer(w.root, "<root>", w.sandbox, "<sandbox>", w.memberID, "<member>",
				unknown, "<id>").Replace(text)
			text = incarnation.ReplaceAllString(text, `"paneIncarnation":"<incarnation>"`)
			text = bindingID.ReplaceAllString(text, `"bindingId":"<binding>"`)
			return clock.ReplaceAllString(text, `$1:0`)
		}
		var got []string
		record := func(operation, input string, status int, answer string) {
			got = append(got, fmt.Sprintf("%s %s -> %d %s", operation, normalize(input), status, normalize(answer)))
		}
		call := func(operation, input string) string {
			status, answer := w.api(operation, input)
			record(operation, input, status, answer)
			return answer
		}
		member := `{"identityId":"` + w.memberID + `"}`
		opened := call("terminal.open", member)
		terminal := liveTerminalID.FindString(opened)
		if terminal == "" {
			t.Fatalf("%s terminal.open answered no terminal: %s", w.rt.name, opened)
		}
		// The terminal's shell becomes idle once it has started; a run
		// before that is TERMINAL_BUSY. Only the settled answer is paired.
		run := `{"identityId":"` + w.memberID + `","terminalId":"` + terminal + `","command":"true"}`
		deadline := time.Now().Add(10 * time.Second)
		for {
			status, answer := w.api("terminal.run", run)
			if !strings.Contains(answer, `"TERMINAL_BUSY"`) || time.Now().After(deadline) {
				record("terminal.run", run, status, answer)
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		call("terminal.run", `{"identityId":"`+w.memberID+`","terminalId":"term_`+strings.Repeat("0", 32)+`","command":"true"}`)
		target := call("terminal.command.target", member)
		var observed struct {
			Cwd, BindingID, PaneIncarnation string
		}
		_ = json.Unmarshal([]byte(strings.SplitN(target, "|", 2)[0]), &observed)
		memberTarget, _ := json.Marshal(map[string]any{"command": "true", "target": map[string]any{"kind": "member",
			"identityId": w.memberID, "cwd": observed.Cwd, "bindingId": observed.BindingID,
			"paneIncarnation": observed.PaneIncarnation}})
		call("terminal.command.run", string(memberTarget))
		call("terminal.command.keep", `{"runId":"`+unknown+`"}`)
		call("terminal.saved.list", `{}`)
		call("terminal.saved.get", `{"terminalId":"`+unknown+`"}`)
		call("terminal.saved.move", `{"terminalId":"`+unknown+`","expectedRevision":1,"placement":{"kind":"local"}}`)
		call("terminal.saved.openShell", `{"terminalId":"`+unknown+`","expectedRevision":1}`)
		call("terminal.saved.remove", `{"terminalId":"`+unknown+`","expectedRevision":1}`)
		call("terminal.resume", member)
		call("terminal.relaunch", `{"identityId":"`+w.memberID+`","kind":"shell"}`)
		call("terminal.close", `{"terminalId":"`+terminal+`","force":true}`)
		answers[w.rt.name] = got
	})
	for _, line := range answers["go"] {
		t.Logf("go: %s", line)
	}
	native, ok := answers["native"]
	if !ok {
		return
	}
	for i, goAnswer := range answers["go"] {
		if goAnswer != native[i] {
			t.Errorf("live terminal command answer differs\n    go: %s\nnative: %s", goAnswer, native[i])
		}
	}
}

// TestAPIMemberShellAndStopMatchNativeBytes is CLI-30 batch 2, slice 4:
// shell.run in a live member's verified directory, then identity.stop's
// misses, its kept-pane stop and its closing stop, with whether the member's
// pane survives each. Only ids, the root and times are normalized.
func TestAPIMemberShellAndStopMatchNativeBytes(t *testing.T) {
	t.Parallel()
	unknown := randomUUID(t)
	clock := regexp.MustCompile(`("[a-zA-Z]*(Ms|At)"):\d+`)
	answers := map[string][]string{}
	forEachLiveAPIRuntime(t, func(t *testing.T, w *liveAPIWorld) {
		normalize := func(text string) string {
			text = strings.NewReplacer(w.root, "<root>", w.sandbox, "<sandbox>", w.memberID, "<member>",
				unknown, "<id>").Replace(text)
			return clock.ReplaceAllString(text, `$1:0`)
		}
		// The member's own pane process, by exact pid: a stop may end only
		// this private world's member, and a refused stop must leave it.
		panePID := strings.TrimSpace(w.server.Run("display-message", "-p", "-t", w.pane, "#{pane_pid}"))
		paneAlive := func() bool {
			for _, line := range strings.Split(strings.TrimSpace(w.server.Run("list-panes", "-a", "-F", "#{pane_id} #{pane_pid}")), "\n") {
				if line == w.pane+" "+panePID {
					return true
				}
			}
			return false
		}
		var got []string
		call := func(operation, input string) {
			status, answer := w.api(operation, input)
			got = append(got, fmt.Sprintf("%s %s -> %d %s | pane=%t", operation, normalize(input), status,
				normalize(answer), paneAlive()))
		}
		call("shell.run", `{"identityId":"`+w.memberID+`","command":"pwd; printf out; printf err >&2; exit 3"}`)
		call("shell.run", `{"identityId":"`+unknown+`","command":"true"}`)
		call("identity.stop", `{"identityId":"`+unknown+`","expectedName":"Peer","close":false}`)
		call("identity.stop", `{"identityId":"`+w.memberID+`","expectedName":"Other","close":false}`)
		call("identity.stop", `{"identityId":"`+w.memberID+`","expectedName":"Peer","close":false}`)
		call("identity.stop", `{"identityId":"`+w.memberID+`","expectedName":"Peer","close":true}`)
		if strings.Contains(got[len(got)-1], `"error"`) && !paneAlive() {
			t.Fatalf("%s: a refused stop ended the member's pane process %s", w.rt.name, panePID)
		}
		answers[w.rt.name] = got
	})
	for _, line := range answers["go"] {
		t.Logf("go: %s", line)
	}
	native, ok := answers["native"]
	if !ok {
		return
	}
	for i, goAnswer := range answers["go"] {
		if goAnswer != native[i] {
			t.Errorf("live shell or stop answer differs\n    go: %s\nnative: %s", goAnswer, native[i])
		}
	}
}

// liveAPISession is one `tmt api --session` on the live world: each frame
// is written only after the previous answer was read, and every read is
// bounded.
type liveAPISession struct {
	t      *testing.T
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	frames chan string
}

func (w *liveAPIWorld) session(label string) *liveAPISession {
	w.t.Helper()
	cmd := exec.CommandContext(w.ctx, w.rt.executable, "api", "--session")
	cmd.Dir, cmd.Env = w.sandbox, w.outside
	stdin, err := cmd.StdinPipe()
	if err != nil {
		w.t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		w.t.Fatal(err)
	}
	if err := clitest.Start(cmd); err != nil {
		w.t.Fatal(err)
	}
	frames := make(chan string, 64)
	go func() {
		reader := bufio.NewReader(stdout)
		for {
			line, err := reader.ReadString('\n')
			if line != "" {
				frames <- strings.TrimSuffix(line, "\n")
			}
			if err != nil {
				close(frames)
				return
			}
		}
	}()
	s := &liveAPISession{t: w.t, cmd: cmd, stdin: stdin, frames: frames}
	// The child is this test's own unreaped process, so its handle names it
	// exactly: one that does not end on its input's end is killed, and the
	// test fails with the session named.
	w.t.Cleanup(func() {
		_ = stdin.Close()
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
			<-done
			w.t.Errorf("%s api --session %q (process %d) did not end within 10s of its input's end", w.rt.name, label, cmd.Process.Pid)
		}
	})
	return s
}

// request writes one frame and returns every frame up to its final answer:
// commandOutput progress frames, then the answer.
func (s *liveAPISession) request(operation, input string) []string {
	s.t.Helper()
	if _, err := io.WriteString(s.stdin, `{"version":1,"operation":"`+operation+`","input":`+input+"}\n"); err != nil {
		s.t.Fatalf("%s: %v", operation, err)
	}
	var out []string
	for {
		select {
		case frame, ok := <-s.frames:
			if !ok {
				return append(out, "<closed>")
			}
			out = append(out, frame)
			if !strings.HasPrefix(frame, `{"commandOutput"`) {
				return out
			}
		case <-time.After(20 * time.Second):
			s.t.Fatalf("%s: no answer within 20 s", operation)
		}
	}
}

// end closes stdin and returns the session's exit status.
func (s *liveAPISession) end() int {
	s.t.Helper()
	_ = s.stdin.Close()
	done := make(chan error, 1)
	go func() { done <- s.cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		s.t.Fatal("the session did not end after stdin closed")
	}
	return s.cmd.ProcessState.ExitCode()
}

// TestAPISavedTerminalCommandsMatchNativeBytes is CLI-30 batch 2's framed
// session slice: terminal.command.run and keep on `tmt api --session`
// (once per session, then the saved result kept), the saved terminal's
// list, get, move, openShell and remove by revision, and a streamed run's
// progress frames. Only ids, the state root, times and run ids are
// normalized.
func TestAPISavedTerminalCommandsMatchNativeBytes(t *testing.T) {
	t.Parallel()
	clock := regexp.MustCompile(`("[a-zA-Z]*(Ms|At)"):\d+`)
	uuid := regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	answers := map[string][]string{}
	forEachLiveAPIRuntime(t, func(t *testing.T, w *liveAPIWorld) {
		t.Cleanup(w.closeAll)
		var ids []string
		normalize := func(text string) string {
			text = strings.NewReplacer(w.root, "<root>", w.sandbox, "<sandbox>", w.memberID, "<member>").Replace(text)
			for _, id := range uuid.FindAllString(text, -1) {
				if !slices.Contains(ids, id) {
					ids = append(ids, id)
				}
			}
			for i, id := range ids {
				text = strings.ReplaceAll(text, id, fmt.Sprintf("<id-%d>", i+1))
			}
			for _, id := range liveTerminalID.FindAllString(text, -1) {
				text = strings.ReplaceAll(text, id, "<terminal>")
			}
			text = savedShellID.ReplaceAllString(text, "<shell>")
			text = incarnationField.ReplaceAllString(text, `"paneIncarnation":"<incarnation>"`)
			return clock.ReplaceAllString(text, `$1:0`)
		}
		var got []string
		record := func(label string, frames ...string) {
			got = append(got, label+" -> "+normalize(strings.Join(frames, " || ")))
		}
		field := func(frame, name string) any {
			var value map[string]any
			_ = json.Unmarshal([]byte(frame), &value)
			return value[name]
		}

		session := w.session("command target")
		target := session.request("terminal.command.target", `{"identityId":"`+w.memberID+`"}`)
		record("target", target...)
		var observed struct{ Cwd, BindingID, PaneIncarnation string }
		_ = json.Unmarshal([]byte(target[len(target)-1]), &observed)
		memberTarget, _ := json.Marshal(map[string]any{"kind": "member", "identityId": w.memberID,
			"cwd": observed.Cwd, "bindingId": observed.BindingID, "paneIncarnation": observed.PaneIncarnation})
		run := `{"command":"printf out; printf err >&2; exit 2","target":` + string(memberTarget) + `}`
		ran := session.request("terminal.command.run", run)
		record("run", ran...)
		record("run again", session.request("terminal.command.run", run)...)
		runID, _ := field(ran[len(ran)-1], "runId").(string)
		kept := session.request("terminal.command.keep", `{"runId":"`+runID+`"}`)
		record("keep", kept...)
		record("keep again", session.request("terminal.command.keep", `{"runId":"`+runID+`"}`)...)
		got = append(got, fmt.Sprintf("session exit -> %d", session.end()))

		savedID, _ := field(kept[len(kept)-1], "terminalId").(string)
		revision := func(frame string) int {
			value, _ := field(frame, "revision").(float64)
			return int(value)
		}
		current := revision(kept[len(kept)-1])
		call := func(label, operation, input string) string {
			status, answer := w.api(operation, input)
			got = append(got, fmt.Sprintf("%s -> %d %s", label, status, normalize(answer)))
			return strings.SplitN(answer, "|", 2)[0]
		}
		call("saved.list", "terminal.saved.list", `{}`)
		call("saved.get", "terminal.saved.get", `{"terminalId":"`+savedID+`"}`)
		moved := call("saved.move local", "terminal.saved.move",
			fmt.Sprintf(`{"terminalId":"%s","expectedRevision":%d,"placement":{"kind":"local"}}`, savedID, current))
		current = revision(moved)
		moved = call("saved.move member", "terminal.saved.move",
			fmt.Sprintf(`{"terminalId":"%s","expectedRevision":%d,"placement":{"kind":"member","identityId":"%s"}}`,
				savedID, current, w.memberID))
		current = revision(moved)
		call("saved.openShell", "terminal.saved.openShell",
			fmt.Sprintf(`{"terminalId":"%s","expectedRevision":%d}`, savedID, current))
		// The saved shell's exact process, recorded on the saved terminal.
		shellPID, shellStart := w.savedShellProcess(savedID)
		listed := call("saved.list after shell", "terminal.saved.list", `{}`)
		if latest := uuidRevision(listed, savedID); latest > 0 {
			current = latest
		}
		call("saved.remove stale", "terminal.saved.remove",
			fmt.Sprintf(`{"terminalId":"%s","expectedRevision":%d}`, savedID, current+7))
		call("saved.remove", "terminal.saved.remove",
			fmt.Sprintf(`{"terminalId":"%s","expectedRevision":%d,"force":true}`, savedID, current))
		if shellPID > 0 {
			deadline := time.Now().Add(5 * time.Second)
			for processLiveAt(shellPID, shellStart) {
				if time.Now().After(deadline) {
					t.Fatalf("%s: the saved shell %d survived its forced removal", w.rt.name, shellPID)
				}
				time.Sleep(25 * time.Millisecond)
			}
		}
		got = append(got, fmt.Sprintf("saved shell recorded -> %t", shellPID > 0))
		call("saved.list after remove", "terminal.saved.list", `{}`)

		streamed := w.session("command stream")
		local, _ := json.Marshal(map[string]any{"kind": "local", "cwd": w.sandbox})
		record("stream run", streamed.request("terminal.command.run",
			`{"command":"printf a; printf b >&2","target":`+string(local)+`,"stream":true}`)...)
		got = append(got, fmt.Sprintf("stream session exit -> %d", streamed.end()))
		answers[w.rt.name] = got
	})
	for _, line := range answers["go"] {
		t.Logf("go: %s", line)
	}
	if native, ok := answers["native"]; ok {
		for i, goAnswer := range answers["go"] {
			if goAnswer != native[i] {
				t.Errorf("saved terminal answer differs\n    go: %s\nnative: %s", goAnswer, native[i])
			}
		}
	}
}

var (
	incarnationField = regexp.MustCompile(`"paneIncarnation":"[^"]*"`)
	savedShellID     = regexp.MustCompile(`saved_[0-9a-f]{32}`)
)

// savedShellProcess reads the saved terminal's recorded shell incarnation.
func (w *liveAPIWorld) savedShellProcess(id string) (int, sys.ProcessStart) {
	w.t.Helper()
	db, err := sql.Open("sqlite", readOnlyOracleDSN(filepath.Join(w.root, w.rt.database)))
	if err != nil {
		w.t.Fatal(err)
	}
	defer db.Close()
	var pid sql.NullInt64
	if err := db.QueryRowContext(w.ctx, "SELECT shell_pid FROM saved_terminals WHERE terminal_id=?", id).Scan(&pid); err != nil ||
		!pid.Valid || pid.Int64 <= 0 {
		return 0, sys.ProcessStart{}
	}
	starts, ok := sys.ReadProcessStarts(w.ctx, []int{int(pid.Int64)})
	if !ok || len(starts) != 1 {
		return int(pid.Int64), sys.ProcessStart{}
	}
	return int(pid.Int64), starts[0]
}

// uuidRevision reads one saved terminal's revision from a saved.list answer.
func uuidRevision(answer, id string) int {
	var list struct {
		Terminals []struct {
			TerminalID string `json:"terminalId"`
			Revision   int    `json:"revision"`
		} `json:"terminals"`
	}
	_ = json.Unmarshal([]byte(answer), &list)
	for _, terminal := range list.Terminals {
		if terminal.TerminalID == id {
			return terminal.Revision
		}
	}
	return 0
}

// TestAPITerminalReadMatchesNativeBytes pairs #7185 terminal.read on a live
// member's extra terminal: its settled screen after a marker line, refused
// input shapes, an unknown terminal and the read after close. Only ids, the
// state root and times are normalized.
func TestAPITerminalReadMatchesNativeBytes(t *testing.T) {
	t.Parallel()
	answers := map[string][]string{}
	forEachLiveAPIRuntime(t, func(t *testing.T, w *liveAPIWorld) {
		t.Cleanup(w.closeAll)
		var terminals []string
		normalize := func(text string) string {
			for _, id := range liveTerminalID.FindAllString(text, -1) {
				if !slices.Contains(terminals, id) {
					terminals = append(terminals, id)
				}
			}
			for i, id := range terminals {
				text = strings.ReplaceAll(text, id, fmt.Sprintf("<terminal-%d>", i+1))
			}
			return strings.NewReplacer(w.root, "<root>", w.sandbox, "<sandbox>", w.memberID, "<member>").Replace(text)
		}
		var got []string
		record := func(operation, input string, status int, answer string) {
			got = append(got, fmt.Sprintf("%s %s -> %d %s", operation, normalize(input), status, normalize(answer)))
		}
		call := func(operation, input string) string {
			status, answer := w.api(operation, input)
			record(operation, input, status, answer)
			return answer
		}
		opened := call("terminal.open", `{"identityId":"`+w.memberID+`"}`)
		terminal := liveTerminalID.FindString(opened)
		if terminal == "" {
			t.Fatalf("%s terminal.open answered no terminal: %s", w.rt.name, opened)
		}
		run := `{"identityId":"` + w.memberID + `","terminalId":"` + terminal + `","command":"printf 'tmt-read-%s\\n' marker"}`
		read := `{"terminalId":"` + terminal + `"}`
		// The typed command follows the prompt on both runtimes (an early
		// line echoes before it).
		w.waitTerminalPrompt(terminal)
		deadline := time.Now().Add(10 * time.Second)
		for {
			status, answer := w.api("terminal.run", run)
			if !strings.Contains(answer, `"TERMINAL_BUSY"`) || time.Now().After(deadline) {
				record("terminal.run", run, status, answer)
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		for {
			status, answer := w.api("terminal.read", read)
			// The marker's output line and the next prompt, not the typed
			// command, settle the screen.
			if strings.Contains(answer, `tmt-read-marker\n$`) || time.Now().After(deadline) {
				record("terminal.read", read, status, answer)
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		call("terminal.read", `{"terminalId":"tmt/terminal/`+terminal+`"}`)
		call("terminal.read", `{"terminalId":"`+terminal+`","extra":1}`)
		call("terminal.read", `{}`)
		call("terminal.read", `{"terminalId":"term_`+strings.Repeat("0", 32)+`"}`)
		call("terminal.close", `{"terminalId":"`+terminal+`","force":true}`)
		call("terminal.read", read)
		answers[w.rt.name] = got
	})
	for _, line := range answers["go"] {
		t.Logf("go: %s", line)
	}
	native, ok := answers["native"]
	if !ok {
		return
	}
	for i, goAnswer := range answers["go"] {
		if goAnswer != native[i] {
			t.Errorf("terminal.read answer differs\n    go: %s\nnative: %s", goAnswer, native[i])
		}
	}
}

// TestTerminalSendRefusalsAndAnswersMatchNativeBytes pairs #7302 around a
// live member's extra terminal: `terminal send` from outside any bound pane
// (no sender), the line and reference rules, terminalSends.list and the
// answers that find nothing open. Only ids, the state root and times are
// normalized.
func TestTerminalSendRefusalsAndAnswersMatchNativeBytes(t *testing.T) {
	t.Parallel()
	unknown := "req_" + randomUUID(t)
	answers := map[string][]string{}
	forEachLiveAPIRuntime(t, func(t *testing.T, w *liveAPIWorld) {
		t.Cleanup(w.closeAll)
		var terminals []string
		normalize := func(text string) string {
			for _, id := range liveTerminalID.FindAllString(text, -1) {
				if !slices.Contains(terminals, id) {
					terminals = append(terminals, id)
				}
			}
			for i, id := range terminals {
				text = strings.ReplaceAll(text, id, fmt.Sprintf("<terminal-%d>", i+1))
			}
			return strings.NewReplacer(w.root, "<root>", w.sandbox, "<sandbox>", w.memberID, "<member>",
				unknown, "<id>", strings.TrimPrefix(unknown, "req_"), "<uuid>", filepath.Base(w.rt.executable)+" ", "<tmt> ").Replace(text)
		}
		var got []string
		call := func(operation, input string) string {
			status, answer := w.api(operation, input)
			got = append(got, fmt.Sprintf("%s %s -> %d %s", operation, normalize(input), status, normalize(answer)))
			return answer
		}
		cli := func(args ...string) {
			res := w.run(w.outside, nil, args...)
			got = append(got, fmt.Sprintf("%s -> %d %s|%s", normalize(strings.Join(args, " ")), res.ExitCode,
				normalize(strings.TrimSpace(string(res.Stdout))), normalize(string(res.Stderr))))
		}
		opened := call("terminal.open", `{"identityId":"`+w.memberID+`"}`)
		terminal := liveTerminalID.FindString(opened)
		if terminal == "" {
			t.Fatalf("%s terminal.open answered no terminal: %s", w.rt.name, opened)
		}
		reference := "tmt/terminal/" + terminal
		for _, json := range []bool{false, true} {
			flags := []string{}
			if json {
				flags = append(flags, "--json")
			}
			cli(append([]string{"terminal", "send", reference, "echo hi"}, flags...)...)
			cli(append([]string{"terminal", "send", reference, "echo a\techo b"}, flags...)...)
			cli(append([]string{"terminal", "send", reference, "   "}, flags...)...)
			cli(append([]string{"terminal", "send", "nope", "echo hi"}, flags...)...)
		}
		call("terminalSends.list", `{}`)
		call("terminalSends.list", `{"extra":1}`)
		call("terminalSends.answer", `{"sendId":"`+unknown+`","allow":true}`)
		call("terminalSends.answer", `{"sendId":"`+unknown+`","allow":false,"via":"phone"}`)
		call("terminalSends.answer", `{"sendId":"`+unknown+`","allow":true,"via":"`+strings.Repeat("v", 65)+`"}`)
		call("terminalSends.answer", `{"sendId":"not-a-request","allow":true}`)
		call("terminalSends.answer", `{"sendId":"`+strings.TrimPrefix(unknown, "req_")+`","allow":true}`)
		call("terminalSends.answer", `{"sendId":"`+unknown+`"}`)
		call("terminal.close", `{"terminalId":"`+terminal+`","force":true}`)
		answers[w.rt.name] = got
	})
	for _, line := range answers["go"] {
		t.Logf("go: %s", line)
	}
	native, ok := answers["native"]
	if !ok {
		return
	}
	for i, goAnswer := range answers["go"] {
		if goAnswer != native[i] {
			t.Errorf("terminal send answer differs\n    go: %s\nnative: %s", goAnswer, native[i])
		}
	}
}

var liveUUID = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// TestTerminalSendTypedAndPendingMatchNativeBytes pairs the #7302 paths a
// person uses: the owning member types from its own pane at once; a second
// agent's line waits for the configured person, who Allows one (typed into
// the terminal) and Denies another; list, show and the terminal's screen
// follow each answer. Ids, the root, the person's name and times are
// normalized.
func TestTerminalSendTypedAndPendingMatchNativeBytes(t *testing.T) {
	t.Parallel()
	clock := regexp.MustCompile(`("[a-zA-Z]*(Ms|At)"):\d+`)
	answers := map[string][]string{}
	forEachLiveAPIRuntime(t, func(t *testing.T, w *liveAPIWorld) {
		t.Cleanup(w.closeAll)
		var person struct {
			IdentityID string `json:"identityId"`
			Name       string `json:"name"`
		}
		_, user := w.api("user.identity", `{}`)
		if err := json.Unmarshal([]byte(strings.SplitN(user, "|", 2)[0]), &person); err != nil || person.IdentityID == "" {
			t.Fatalf("%s user.identity = %s", w.rt.name, user)
		}
		var terminals, ids []string
		normalize := func(text string) string {
			for _, id := range liveTerminalID.FindAllString(text, -1) {
				if !slices.Contains(terminals, id) {
					terminals = append(terminals, id)
				}
			}
			for i, id := range terminals {
				text = strings.ReplaceAll(text, id, fmt.Sprintf("<terminal-%d>", i+1))
			}
			text = strings.NewReplacer(w.root, "<root>", w.sandbox, "<sandbox>", w.memberID, "<member>",
				person.IdentityID, "<person>").Replace(text)
			for _, id := range liveUUID.FindAllString(text, -1) {
				if !slices.Contains(ids, id) {
					ids = append(ids, id)
				}
			}
			for i, id := range ids {
				text = strings.ReplaceAll(text, id, fmt.Sprintf("<id-%d>", i+1))
			}
			if person.Name != "" {
				text = strings.ReplaceAll(text, `"`+person.Name+`"`, `"<person-name>"`)
			}
			return clock.ReplaceAllString(text, `$1:0`)
		}
		var got []string
		record := func(label string, status int, answer string) {
			got = append(got, fmt.Sprintf("%s -> %d %s", normalize(label), status, normalize(answer)))
		}
		call := func(operation, input string) string {
			status, answer := w.api(operation, input)
			record(operation+" "+input, status, answer)
			return answer
		}
		send := func(env []string, terminal, line string, json bool) (int, string) {
			args := []string{"terminal", "send", "tmt/terminal/" + terminal, line}
			if json {
				args = append(args, "--json")
			}
			res := w.run(env, nil, args...)
			return res.ExitCode, strings.TrimSpace(string(res.Stdout)) + "|" + string(res.Stderr)
		}
		idle := func(terminal string) {
			deadline := time.Now().Add(10 * time.Second)
			for time.Now().Before(deadline) {
				_, listed := w.api("terminal.list", `{"identityId":"`+w.memberID+`"}`)
				if strings.Contains(listed, `"terminalId":"`+terminal+`"`) &&
					regexp.MustCompile(`"terminalId":"`+terminal+`"[^}]*"busy":false`).MatchString(listed) {
					return
				}
				time.Sleep(50 * time.Millisecond)
			}
			t.Fatalf("%s terminal %s never became idle", w.rt.name, terminal)
		}
		screen := func(terminal, marker string) {
			deadline := time.Now().Add(10 * time.Second)
			for {
				status, answer := w.api("terminal.read", `{"terminalId":"`+terminal+`"}`)
				if strings.Contains(answer, marker+`\n`) || time.Now().After(deadline) {
					record("terminal.read shows "+marker, status, fmt.Sprint(strings.Contains(answer, marker+`\n`)))
					return
				}
				time.Sleep(50 * time.Millisecond)
			}
		}

		opened := call("terminal.open", `{"identityId":"`+w.memberID+`"}`)
		terminal := liveTerminalID.FindString(opened)
		if terminal == "" {
			t.Fatalf("%s terminal.open answered no terminal: %s", w.rt.name, opened)
		}
		w.waitTerminalPrompt(terminal)
		// The owning member types at once from its own pane.
		status, answer := send(w.inPane, terminal, "printf 'tmt-send-%s\\n' owner", false)
		record("member send human", status, answer)
		screen(terminal, "tmt-send-owner")
		idle(terminal)
		status, answer = send(w.inPane, terminal, "printf 'tmt-send-%s\\n' json", true)
		record("member send json", status, answer)
		screen(terminal, "tmt-send-json")

		// A second agent pane on the same private server asks the person.
		w.server.Run("new-window", "-d", "-t", "live:", "-c", w.sandbox)
		second := strings.TrimSpace(w.server.Run("display-message", "-p", "-t", "live:1.0", "#{pane_id}"))
		asker := slices.Clone(w.outside)
		for _, entry := range w.inPane {
			if strings.HasPrefix(entry, "TMUX=") {
				asker = append(asker, entry)
			}
		}
		asker = append(asker, "TMUX_PANE="+second)
		if res := w.run(asker, nil, "name", "Asker", "--json"); res.ExitCode != 0 {
			t.Fatalf("%s name Asker = %d %s %s", w.rt.name, res.ExitCode, res.Stdout, res.Stderr)
		}
		status, answer = send(asker, terminal, "printf 'tmt-send-%s\\n' allowed", true)
		record("asker send json", status, answer)
		var pending struct {
			SendID string `json:"sendId"`
		}
		_ = json.Unmarshal([]byte(strings.SplitN(answer, "|", 2)[0]), &pending)
		call("terminalSends.list", `{}`)
		call("requests.show", `{"requestId":"`+pending.SendID+`"}`)
		idle(terminal)
		call("terminalSends.answer", `{"sendId":"`+pending.SendID+`","allow":true,"via":"phone"}`)
		screen(terminal, "tmt-send-allowed")
		call("terminalSends.answer", `{"sendId":"`+pending.SendID+`","allow":true}`)
		// One line a second per sender and terminal is a protocol window,
		// not readiness: the next stored send must start outside it.
		time.Sleep(1100 * time.Millisecond)
		status, answer = send(asker, terminal, "printf 'tmt-send-%s\\n' denied", false)
		record("asker send human", status, answer)
		// Native storage/requests/terminal_sends.rs Rate: the same sender's
		// next line to this terminal, at once, stores nothing.
		status, answer = send(asker, terminal, "printf 'tmt-send-%s\\n' rate", true)
		record("asker send inside the rate window", status, answer)
		_, listed := w.api("terminalSends.list", `{}`)
		denied := regexp.MustCompile(`"sendId":"([^"]+)"[^}]*"line":"printf 'tmt-send-%s\\\\n' denied"`).FindStringSubmatch(listed)
		if len(denied) < 2 {
			t.Fatalf("%s pending denied send not listed: %s", w.rt.name, listed)
		}
		call("terminalSends.answer", `{"sendId":"`+denied[1]+`","allow":false}`)
		call("terminalSends.list", `{}`)
		call("requests.show", `{"requestId":"`+denied[1]+`"}`)
		// Native QueueFull: three lines already waiting refuse a fourth.
		// Each stored line starts outside the rate window, retried with native
		// tests/pty_host/terminal_send.rs:160-174's bound: at most 50 sends,
		// 100 ms apart, failing on the 50th refusal (refusals store nothing).
		outsideWindow := func(label, line string) {
			for attempt := 1; ; attempt++ {
				status, answer := send(asker, terminal, line, true)
				if !strings.Contains(answer, "TERMINAL_SEND_RATE") {
					record(label, status, answer)
					return
				}
				if attempt == 50 {
					t.Fatalf("%s the rate window never passed for %s", w.rt.name, label)
				}
				time.Sleep(100 * time.Millisecond)
			}
		}
		for i := 1; i <= 3; i++ {
			outsideWindow(fmt.Sprintf("asker queues line %d", i), fmt.Sprintf("printf 'tmt-send-%%s\\n' queued-%d", i))
		}
		outsideWindow("asker send to a full queue", "printf 'tmt-send-%s\\n' overflow")
		call("terminalSends.list", `{}`)
		call("terminal.close", `{"terminalId":"`+terminal+`","force":true}`)
		answers[w.rt.name] = got
	})
	for _, line := range answers["go"] {
		t.Logf("go: %s", line)
	}
	native, ok := answers["native"]
	if !ok {
		return
	}
	for i, goAnswer := range answers["go"] {
		if goAnswer != native[i] {
			t.Errorf("terminal send path differs\n    go: %s\nnative: %s", goAnswer, native[i])
		}
	}
}
