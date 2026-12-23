//go:build darwin || linux

package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

const inlineHookConfig = `[hooks]
Stop = [{ hooks = [{ type = "command", command = "/user/hook", timeout = 7 }] }]
`

// codexChannelWorld is the codex-channel e2e fixture: the Go
// codex-channel-fixture as "codex", channels opted in through config, and
// a launch pane per session.
type codexChannelWorld struct {
	w      *cliProcessWorld
	base   *cliProcessWorld
	server *tmuxtest.Server
	codex  string
}

type codexSession struct {
	home, pane, log string
	channel         bool
	loop            *runLoop
	step            runStep
}

func (w *cliProcessWorld) newCodexChannelWorld() *codexChannelWorld {
	w.t.Helper()
	writeFixture(w.t, w.config, `{"experimental":{"channel":true}}`)
	base, server := w.paneCaller()
	codex := filepath.Join(w.t.TempDir(), "codex")
	if err := clitest.LinkBuild(w.t.Context(), codex, "../../test/fixtures/codex-channel-fixture"); err != nil {
		w.t.Fatalf("link codex-channel-fixture: %v", err)
	}
	return &codexChannelWorld{w, base, server, codex}
}

// start launches "run [--channel|--no-channel] -s name codex" in a new pane;
// channel is "on", "off" or "default".
func (c *codexChannelWorld) start(name, channel string, extra map[string]string, providerArgs ...string) codexSession {
	c.w.t.Helper()
	pane, loop := c.w.runLoopPane(c.base, c.server, nil)
	return c.launch(pane, loop, false, name, channel, extra, providerArgs...)
}

// resume runs "resume [--channel|--no-channel] name" in prev's pane.
func (c *codexChannelWorld) resume(prev codexSession, name, channel string, extra map[string]string) codexSession {
	c.w.t.Helper()
	return c.launch(prev.pane, prev.loop, true, name, channel, extra)
}

func (c *codexChannelWorld) launch(pane string, loop *runLoop, resume bool, name, channel string, extra map[string]string, providerArgs ...string) codexSession {
	c.w.t.Helper()
	dir := c.w.t.TempDir()
	log := filepath.Join(dir, name+".log")
	peer, err := json.Marshal(map[string]any{"executable": c.w.executable, "args": []string{}})
	if err != nil {
		c.w.t.Fatal(err)
	}
	if mode := extra["MOCK_SANDBOX_MODE"]; mode != "" {
		writeFixture(c.w.t, filepath.Join(dir, "config.toml"), "sandbox_mode = \""+mode+"\"\napproval_policy = \"on-request\"\n")
	}
	if extra["MOCK_DIGEST_INLINE_HOOKS"] == "1" {
		writeFixture(c.w.t, filepath.Join(dir, "config.toml"), inlineHookConfig)
	}
	if extra["MOCK_DIGEST_SETUP"] == "1" {
		observer := map[string]any{"hooks": []any{map[string]any{"type": "command", "command": shellWord(c.w.executable) + " __hook codex", "timeout": 3}}}
		hooks := map[string]any{}
		for _, event := range []string{"SessionStart", "SessionEnd", "UserPromptSubmit", "Stop"} {
			hooks[event] = []any{observer}
		}
		writeFixture(c.w.t, filepath.Join(dir, "hooks.json"), string(mustJSON(c.w.t, map[string]any{"hooks": hooks})))
	}
	// resume finds codex on PATH, as the e2e wrapper directory provided it.
	env := map[string]string{"PATH": filepath.Dir(c.codex) + string(os.PathListSeparator) + c.base.env["PATH"], "HOME": dir, "CODEX_HOME": dir, "MOCK_CHANNEL_LOG": log, "MOCK_AUTOREPLY": "1", "MOCK_PEER": string(peer)}
	for key, value := range extra {
		env[key] = value
	}
	args := []string{"run"}
	if resume {
		args[0] = "resume"
	}
	switch channel {
	case "on":
		args = append(args, "--channel")
	case "off":
		args = append(args, "--no-channel")
	}
	if resume {
		args = append(args, name)
	} else {
		args = append(append(args, "-s", name, c.codex), providerArgs...)
	}
	return codexSession{home: dir, pane: pane, log: log, channel: channel == "on", loop: loop, step: loop.startWith(env, args...)}
}

func (s codexSession) publishDigestStep(t *testing.T, fields any) {
	t.Helper()
	s.prepareDigestStep(t, fields, writeFixture)
}

func (s codexSession) prepareDigestStep(t *testing.T, fields any, write func(*testing.T, string, string)) {
	t.Helper()
	// The provider consumes the file as soon as it appears.
	dest := s.log + ".digest-step"
	write(t, dest+".tmp", string(mustJSON(t, fields)))
	if err := os.Rename(dest+".tmp", dest); err != nil {
		t.Fatal(err)
	}
}

// events are the fixture's complete JSON lines named name.
func (s codexSession) events(t *testing.T, name string) []map[string]any {
	t.Helper()
	file, err := os.Open(s.log)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var out []map[string]any
	reader := bufio.NewReader(file)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			break // an incomplete last line is still being written
		}
		var event map[string]any
		if json.Unmarshal([]byte(line), &event) == nil && event["event"] == name {
			out = append(out, event)
		}
	}
	return out
}

func (s codexSession) replyReceipt(t *testing.T, binary, message string) (string, string) {
	t.Helper()
	var content string
	waitWithin(t, 10*time.Second, "deferred reply input published after native receipt", func() bool {
		for _, event := range s.events(t, "channel") {
			if text, _ := event["content"].(string); strings.Contains(text, message) {
				content = text
				return true
			}
		}
		return false
	})
	receipt := regexp.MustCompile(regexp.QuoteMeta(binary) + ` reply (\S+) --receipt (\S+) --message <text>`).FindStringSubmatch(content)
	if receipt == nil {
		t.Fatalf("no reply command in %q", content)
	}
	return receipt[1], receipt[2]
}

// records are the Codex channel records under the state root.
func (c *codexChannelWorld) records() []map[string]any {
	c.w.t.Helper()
	dir := filepath.Join(c.w.root, "channels", "codex")
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		c.w.t.Fatal(err)
	}
	var out []map[string]any
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".json") {
			record := jsonValue(c.w.t, mustRead(c.w.t, filepath.Join(dir, entry.Name()))).(map[string]any)
			record["_file"] = filepath.Join(dir, entry.Name())
			out = append(out, record)
		}
	}
	return out
}

// ready waits for the fixture foreground, its admission and, opted in, its
// channel Ready (the e2e bounds: 30 s start, 15 s admission).
func (c *codexChannelWorld) ready(s codexSession) {
	t := c.w.t
	t.Helper()
	waitWithin(t, 30*time.Second, "mock foreground started", func() bool { return len(s.events(t, "started")) == 1 })
	deadline := time.Now().Add(15 * time.Second)
	waitWithin(t, 15*time.Second, "foreground admitted", func() bool {
		return c.base.withPane(s.pane).jsonCommand("whoami")["sessionState"] == "running"
	})
	if s.channel {
		foreground := s.events(t, "started")[0]["pid"]
		waitWithin(t, time.Until(deadline), "channel Ready for the admitted foreground", func() bool {
			for _, record := range c.records() {
				if field(record, "foreground.state") == "known" && field(record, "foreground.process.pid") == foreground && field(record, "ready.thread") != nil {
					return true
				}
			}
			return false
		})
	}
}

func (c *codexChannelWorld) quit(s codexSession) {
	c.w.t.Helper()
	writeFixture(c.w.t, s.log+".quit", "")
	if code := s.step.wait(); code != "0" {
		c.w.t.Fatalf("launcher exit %s", code)
	}
}

func (c *codexChannelWorld) capture(pane string) string {
	return c.server.Run("capture-pane", "-p", "-J", "-S", "-200", "-t", pane)
}

// writes are the traced input calls that target pane.
func writes(trace *tmuxTrace, pane string) []string {
	target := regexp.MustCompile(regexp.QuoteMeta(pane) + `([^0-9]|$)`)
	var out []string
	for _, line := range trace.invocations() {
		name, _, _ := strings.Cut(line, "\t")
		if (name == "send-keys" || name == "paste-buffer" || name == "load-buffer" || name == "set-buffer") && target.MatchString(line) {
			out = append(out, line)
		}
	}
	return out
}

func (c *codexChannelWorld) requirePlainPaste(s codexSession, name, message string) {
	t := c.w.t
	t.Helper()
	traced, trace := traceTmux(t, c.base)
	if result := traced.run("talk", name, message, "--detach", "--json"); result.ExitCode != 0 {
		t.Fatalf("talk %+v", result)
	}
	waitWithin(t, 10*time.Second, "foreground processed paste", func() bool {
		for _, event := range s.events(t, "paste") {
			if line, _ := event["line"].(string); strings.Contains(line, message) {
				return true
			}
		}
		return false
	})
	if len(s.events(t, "queue")) != 0 || len(writes(trace, s.pane)) == 0 {
		t.Fatalf("queue %v writes %q", s.events(t, "queue"), writes(trace, s.pane))
	}
}

// retainedUnknown reconstructs the pre-publication window on a real launch.
// A stopped server alone cannot establish that the foreground ended.
func (c *codexChannelWorld) retainedUnknown(name string) (codexSession, string, map[string]any) {
	w := c.w
	t := w.t
	t.Helper()
	old := c.start(name, "on", map[string]string{"MOCK_AUTOREPLY": "0"})
	c.ready(old)
	original := c.records()[0]
	file := original["_file"].(string)
	record := maps.Clone(original)
	delete(record, "_file")
	record["foreground"] = map[string]any{"state": "unknown"}
	writeFixture(t, file, string(mustJSON(t, record)))
	w.signal(int64(field(original, "launchOwner.pid").(float64)), "KILL")
	writeFixture(t, old.log+".quit", "")
	foreground := int64(field(original, "foreground.process.pid").(float64))
	generation := filepath.Join(filepath.Dir(file), original["generation"].(string))
	waitWithin(t, 10*time.Second, "owned processes ended", func() bool {
		_, ended := old.step.ended()
		_, err := os.Stat(generation)
		return ended && !w.processAlive(foreground) && os.IsNotExist(err)
	})
	return old, file, original
}

// codexChannelRuntime runs the go arm only: the frozen native oracle
// predates the current Codex launch arguments (its Default run adds
// --add-dir and launch hooks) and the strict missing-app-server refusal.
func codexChannelRuntime(t *testing.T, test func(t *testing.T, w *cliProcessWorld)) {
	t.Helper()
	runCLIWorlds(t, false, test)
}

// Ported: Codex channel launch, delivery and hook cases
// (codex-channel.e2e). The fixture is the Go codex-channel-fixture.
func TestCodexChannelProcess(t *testing.T) {
	t.Parallel()
	if flavor.Trial {
		t.Skip("channels are not in the trial build")
	}
	// Ported: Default launches plain Codex without enrollment and processes
	// paste.
	t.Run("default plain", func(t *testing.T) {
		t.Parallel()
		codexChannelRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			c := w.newCodexChannelWorld()
			worker := c.start("Default", "default", nil)
			c.ready(worker)
			if len(c.records()) != 0 || len(worker.events(t, "thread-start")) != 0 || len(worker.events(t, "attached")) != 0 {
				t.Fatal("Default enrolled a channel")
			}
			args, _ := worker.events(t, "started")[0]["args"].([]any)
			if len(args) != 3 || args[0] != "--no-daemon" || args[1] != "-c" || !strings.Contains(args[2].(string), " __digest-hook codex --discover-launch") {
				t.Fatalf("started args %v", args)
			}
			if strings.Contains(c.capture(worker.pane), "uses paste delivery:") {
				t.Fatal("Default printed a paste-delivery notice")
			}
			c.requirePlainPaste(worker, "Default", "default plain control")
			c.quit(worker)
			if len(c.records()) != 0 {
				t.Fatal("records left")
			}
		})
	})

	// Ported: explicit opt-in enrolls on a qualified build and cleans the
	// owned endpoint on Ctrl-C.
	t.Run("opt-in Ctrl-C cleanup", func(t *testing.T) {
		t.Parallel()
		codexChannelRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			c := w.newCodexChannelWorld()
			worker := c.start("OptIn", "on", nil)
			c.ready(worker)
			records := c.records()
			if len(records) != 1 {
				t.Fatalf("records %v", records)
			}
			record := records[0]
			traced, trace := traceTmux(t, c.base)
			if result := traced.run("talk", "OptIn", "opt-in native", "--detach", "--json"); result.ExitCode != 0 {
				t.Fatalf("talk %+v", result)
			}
			if len(worker.events(t, "queue")) != 1 || len(worker.events(t, "paste")) != 0 || len(writes(trace, worker.pane)) != 0 {
				t.Fatalf("queue %v paste %v writes %q", worker.events(t, "queue"), worker.events(t, "paste"), writes(trace, worker.pane))
			}
			c.server.Run("send-keys", "-t", worker.pane, "C-c")
			if code := worker.step.wait(); code != "130" {
				t.Fatalf("Ctrl-C exit %s", code)
			}
			serverPID := int64(field(record, "ready.server.pid").(float64))
			file := record["_file"].(string)
			generation := filepath.Join(filepath.Dir(file), record["generation"].(string))
			waitWithin(t, 10*time.Second, "endpoint, capability and record cleanup", func() bool {
				_, fileErr := os.Stat(file)
				_, generationErr := os.Stat(generation)
				return !w.processAlive(serverPID) && os.IsNotExist(fileErr) && os.IsNotExist(generationErr)
			})
		})
	})

	// Ported: an unqualified build, a qualification advisory and a missing
	// app-server do not affect plain Default launch; strict mode fails.
	for _, failure := range []struct {
		reason string
		extra  map[string]string
	}{
		{"unqualified build", map[string]string{"MOCK_VERSION": "0.160.1"}},
		{"qualification advisory", map[string]string{"MOCK_VERSION": "0.159.4"}},
		{"missing app-server", map[string]string{"MOCK_SERVER_FAILURE": "1"}},
	} {
		t.Run(failure.reason, func(t *testing.T) {
			t.Parallel()
			codexChannelRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				c := w.newCodexChannelWorld()
				worker := c.start("Fallback", "default", failure.extra)
				c.ready(worker)
				if strings.Contains(c.capture(worker.pane), "uses paste delivery:") || len(c.records()) != 0 || len(worker.events(t, "thread-start")) != 0 {
					t.Fatal("Default launch changed by the channel failure")
				}
				c.requirePlainPaste(worker, "Fallback", "plain control")
				c.quit(worker)
				strict := c.start("Strict", "on", failure.extra)
				waitWithin(t, 30*time.Second, "strict launch refused", func() bool { _, ended := strict.step.ended(); return ended })
				if code, _ := strict.step.ended(); code != "1" {
					t.Fatalf("strict exit %s", code)
				}
				if len(strict.events(t, "started")) != 0 || strings.Contains(c.capture(strict.pane), "uses paste delivery:") || len(c.records()) != 0 {
					t.Fatal("strict launch started or enrolled")
				}
			})
		})
	}

	// Ported: queue receipt is delivery only; durable reply completes and
	// name/raw sends never paste.
	t.Run("queue receipt is delivery only", func(t *testing.T) {
		t.Parallel()
		codexChannelRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			c := w.newCodexChannelWorld()
			worker := c.start("Worker", "on", map[string]string{"MOCK_AUTOREPLY": "0"})
			c.ready(worker)
			traced, trace := traceTmux(t, c.base)
			receipt := regexp.MustCompile(regexp.QuoteMeta(w.binary) + ` reply (\S+) --receipt (\S+) --message <text>`)
			for _, target := range []string{"Worker", worker.pane} {
				message := "native to " + target
				result := traced.jsonCommand("talk", target, message, "--detach")
				if result["status"] != "sent" || result["response"] != nil {
					t.Fatalf("talk %s %v", target, result)
				}
				id := result["requestId"].(string)
				if rows := w.rows("SELECT body FROM request_responses WHERE request_id = '" + id + "'"); len(rows) != 0 {
					t.Fatalf("response before reply %v", rows)
				}
				var content string
				waitWithin(t, 10*time.Second, "accepted input published by the foreground", func() bool {
					for _, event := range worker.events(t, "channel") {
						if text, _ := event["content"].(string); strings.Contains(text, message) {
							content = text
							return true
						}
					}
					return false
				})
				match := receipt.FindStringSubmatch(content)
				if match == nil {
					t.Fatalf("no reply command in %q", content)
				}
				c.base.withPane(worker.pane).jsonCommand("reply", match[1], "--receipt", match[2], "--message", "durable-only")
				requireJSONEqual(t, "durable reply", w.rows("SELECT body FROM request_responses WHERE request_id = '"+id+"'"), []map[string]any{{"body": "durable-only"}})
			}
			if len(worker.events(t, "queue")) != 2 || len(worker.events(t, "paste")) != 0 || len(writes(trace, worker.pane)) != 0 {
				t.Fatalf("queue %v paste %v writes %q", worker.events(t, "queue"), worker.events(t, "paste"), writes(trace, worker.pane))
			}
			c.quit(worker)
			waitWithin(t, 5*time.Second, "exact record retired", func() bool { return len(c.records()) == 0 })
		})
	})

	// Ported: internal, lost and archived receipts are terminal with one
	// queue frame and no fallback.
	for _, receipt := range []struct{ mode, code string }{
		{"internal", "DELIVERY_UNCERTAIN"}, {"lost", "DELIVERY_UNCERTAIN"}, {"archived", "DELIVERY_PREPARATION_FAILED"},
	} {
		t.Run(receipt.mode+" receipt is terminal", func(t *testing.T) {
			t.Parallel()
			codexChannelRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				c := w.newCodexChannelWorld()
				worker := c.start("Worker", "on", map[string]string{"MOCK_RECEIPT": receipt.mode, "MOCK_AUTOREPLY": "0"})
				c.ready(worker)
				traced, trace := traceTmux(t, c.base)
				traced.commandError(1, receipt.code, "talk", "Worker", "one attempt", "--detach", "--json")
				if len(worker.events(t, "queue")) != 1 || len(worker.events(t, "channel")) != 0 || len(worker.events(t, "paste")) != 0 || len(writes(trace, worker.pane)) != 0 {
					t.Fatalf("queue %v channel %v paste %v writes %q", worker.events(t, "queue"), worker.events(t, "channel"), worker.events(t, "paste"), writes(trace, worker.pane))
				}
				c.quit(worker)
			})
		})
	}

	// Ported: first opt-in channel hook remembers its session and model
	// without replacing foreground admission.
	t.Run("first hook remembers session and model", func(t *testing.T) {
		t.Parallel()
		codexChannelRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			c := w.newCodexChannelWorld()
			worker := c.start("HookModel", "on", map[string]string{"MOCK_HOOK_MODEL": "fixture-hook-model"})
			c.ready(worker)
			record := c.records()[0]
			foreground := field(record, "foreground.process")
			traced, trace := traceTmux(t, c.base)
			if result := traced.run("talk", "HookModel", "observe first hook model", "--detach", "--json"); result.ExitCode != 0 {
				t.Fatalf("talk %+v", result)
			}
			waitWithin(t, 10*time.Second, "real first enrolled hook", func() bool { return len(worker.events(t, "hook")) == 1 })
			hook := worker.events(t, "hook")[0]
			stdout, _ := hook["stdout"].(string)
			if hook["ok"] != true || hook["stderr"] != "" || !strings.Contains(stdout, "HookModel") {
				t.Fatalf("hook %v", hook)
			}
			if context, _ := field(jsonValue(t, []byte(stdout)).(map[string]any), "hookSpecificOutput.additionalContext").(string); !strings.Contains(context, "HookModel") {
				t.Fatalf("hook context %q", stdout)
			}
			saved := w.rows(`SELECT b.runtime_pid, b.runtime_start_identity, b.observed_provider_session_id, p.provider_session_id, p.driver_state
				FROM bindings b JOIN identity_session_preferences p ON b.identity_id = p.identity_id JOIN identities i ON i.id = b.identity_id WHERE i.name = 'HookModel'`)[0]
			thread := field(record, "ready.thread")
			if float64(saved["runtime_pid"].(int64)) != field(foreground.(map[string]any), "pid") || saved["runtime_start_identity"] != field(foreground.(map[string]any), "start") ||
				float64(saved["runtime_pid"].(int64)) == field(record, "ready.server.pid") || saved["observed_provider_session_id"] != thread || saved["provider_session_id"] != thread {
				t.Fatalf("saved %v record %v", saved, record)
			}
			requireSubset(t, jsonValue(t, []byte(saved["driver_state"].(string))).(map[string]any), map[string]any{"model": "fixture-hook-model"})
			requireJSONEqual(t, "foreground kept", field(c.records()[0], "foreground.process"), foreground)
			if len(worker.events(t, "queue")) != 1 || len(worker.events(t, "paste")) != 0 || len(writes(trace, worker.pane)) != 0 {
				t.Fatalf("queue %v paste %v writes %q", worker.events(t, "queue"), worker.events(t, "paste"), writes(trace, worker.pane))
			}
			serverPID := int64(field(record, "ready.server.pid").(float64))
			c.quit(worker)
			waitWithin(t, 5*time.Second, "owned app-server and enrollment gone", func() bool { return !w.processAlive(serverPID) && len(c.records()) == 0 })
		})
	})

	// Ported: preserves private Codex permissions and user roots under each
	// sandbox mode.
	for _, mode := range []string{"workspace-write", "read-only", "danger-full-access"} {
		t.Run("permissions "+mode, func(t *testing.T) {
			t.Parallel()
			codexChannelRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				c := w.newCodexChannelWorld()
				userRoot := filepath.Join(t.TempDir(), "user-writable-root")
				if err := os.Mkdir(userRoot, 0o700); err != nil {
					t.Fatal(err)
				}
				worker := c.start("Permissions", "off", map[string]string{"MOCK_SANDBOX_MODE": mode}, "--add-dir", userRoot)
				config := filepath.Join(worker.home, "config.toml")
				original := string(mustRead(t, config))
				c.ready(worker)
				args, _ := worker.events(t, "started")[0]["args"].([]any)
				if len(args) != 5 || args[0] != "--no-daemon" || args[1] != "--add-dir" || args[2] != userRoot || args[3] != "-c" ||
					!strings.Contains(args[4].(string), " __digest-hook codex --discover-launch") {
					t.Fatalf("started args %v", args)
				}
				if string(mustRead(t, config)) != original {
					t.Fatal("config.toml changed")
				}
				c.quit(worker)
				if len(c.records()) != 0 {
					t.Fatal("records left")
				}
			})
		})
	}

	// Ported: pre-admission enrollment wins route selection even without a
	// preferred harness.
	t.Run("enrollment selects the route", func(t *testing.T) {
		t.Parallel()
		codexChannelRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			c := w.newCodexChannelWorld()
			worker := c.start("Worker", "on", map[string]string{"MOCK_AUTOREPLY": "0"})
			c.ready(worker)
			record := c.records()[0]
			const clearPreference = `UPDATE identity_session_preferences SET preferred_harness = NULL, channel = NULL,
				remembered_harness = NULL, runtime_mode = NULL, provider_session_id = NULL`
			w.mutate(clearPreference)
			traced, trace := traceTmux(t, c.base)
			// With no preferred harness, enrollment alone selects Codex and its
			// queue transport.
			if result := traced.run("talk", "Worker", "enrollment selects native", "--detach", "--json"); result.ExitCode != 0 {
				t.Fatalf("talk %+v", result)
			}
			if n := len(worker.events(t, "queue")); n != 1 {
				t.Fatalf("queue %d", n)
			}
			binding := sqlText(record["bindingId"].(string))
			if len(w.rows("SELECT id FROM bindings WHERE id = "+binding)) != 1 {
				t.Fatalf("binding %v missing", record["bindingId"])
			}
			w.mutate(`UPDATE bindings SET runtime_state = 'unknown', last_transition = NULL, runtime_pid = NULL,
				runtime_start_identity = NULL, observed_provider_session_id = NULL, launch_owner_pid = NULL,
				launch_owner_start_identity = NULL WHERE id = `+binding, clearPreference)
			for _, target := range []string{"Worker", worker.pane} {
				traced.commandError(1, "DELIVERY_PREPARATION_FAILED", "talk", target, "pending launch", "--detach", "--json")
			}
			if len(worker.events(t, "queue")) != 1 || len(writes(trace, worker.pane)) != 0 {
				t.Fatalf("queue %v writes %q", worker.events(t, "queue"), writes(trace, worker.pane))
			}
			c.quit(worker)
		})
	})

	// Ported: unattributed records warn by name at both paste sites without
	// blocking an unrelated pane.
	t.Run("unattributed record warns", func(t *testing.T) {
		t.Parallel()
		codexChannelRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			c := w.newCodexChannelWorld()
			plain := c.start("Plain", "off", map[string]string{"MOCK_AUTOREPLY": "0"})
			c.ready(plain)
			dir := filepath.Join(w.root, "channels", "codex")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(dir, "0b7f3c1e-5a2d-4e8f-9c6b-1d2e3f4a5b6c.json")
			if err := os.WriteFile(file, []byte("{ invalid"), 0o600); err != nil {
				t.Fatal(err)
			}
			traced, trace := traceTmux(t, c.base)
			warning := "Skipped channel record " + file
			named := traced.run("talk", "Plain", "named baseline", "--detach", "--json")
			if named.ExitCode != 0 || !strings.Contains(string(named.Stderr), warning) {
				t.Fatalf("named talk %+v stderr %q", named, named.Stderr)
			}
			waitWithin(t, 10*time.Second, "named paste control", func() bool {
				for _, event := range plain.events(t, "paste") {
					if line, _ := event["line"].(string); strings.Contains(line, "named baseline") {
						return true
					}
				}
				return false
			})
			c.quit(plain)
			c.server.Run("set-option", "-p", "-u", "-t", plain.pane, w.agentOption())
			c.base.withPane(plain.pane).jsonCommand("unbind")
			raw := traced.run("talk", plain.pane, "# raw baseline", "--detach", "--no-preamble", "--json")
			if raw.ExitCode != 0 || !strings.Contains(string(raw.Stderr), warning) {
				t.Fatalf("raw talk %+v stderr %q", raw, raw.Stderr)
			}
			if len(writes(trace, plain.pane)) == 0 || string(mustRead(t, file)) != "{ invalid" {
				t.Fatal("raw talk did not paste, or the record changed")
			}
		})
	})

	// Ported: exact resume in each mode uses the remembered thread, or
	// refuses a failed channel resume, without substitution.
	for _, step := range []struct{ mode, failure string }{
		{"default", ""}, {"off", ""}, {"on", ""},
		{"default", "refused"}, {"default", "mismatch"}, {"on", "refused"}, {"on", "mismatch"},
	} {
		t.Run("exact resume "+step.mode+" "+step.failure, func(t *testing.T) {
			t.Parallel()
			codexChannelRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				c := w.newCodexChannelWorld()
				usesChannel := step.mode != "off"
				first := c.start("Resume", "on", nil)
				c.ready(first)
				original := field(c.records()[0], "ready.thread").(string)
				c.quit(first)
				// The fixture has no provider lifecycle hooks: seed only the
				// hook-owned preference; the CLI selects the exact session.
				w.mutate(`UPDATE identity_session_preferences SET remembered_harness = 'codex', runtime_mode = 'embedded',
					provider_session_id = ` + sqlText(original) + ` WHERE identity_id = (SELECT id FROM identities WHERE name = 'Resume')`)
				extra := map[string]string{}
				if step.failure != "" {
					extra["MOCK_RESUME_FAILURE"] = step.failure
				}
				resumed := c.resume(first, "Resume", step.mode, extra)
				if usesChannel && step.failure != "" {
					waitWithin(t, 30*time.Second, "strict exact-resume refusal", func() bool { _, ended := resumed.step.ended(); return ended })
					if code, _ := resumed.step.ended(); code != "1" {
						t.Fatalf("exit %s", code)
					}
					if len(resumed.events(t, "started")) != 0 || len(resumed.events(t, "thread-start")) != 0 || len(resumed.events(t, "thread-resume")) != 1 ||
						len(c.records()) != 0 || strings.Contains(c.capture(resumed.pane), "uses paste delivery:") {
						t.Fatal("refused resume started, substituted or enrolled")
					}
					return
				}
				resumed.channel = usesChannel
				c.ready(resumed)
				resumes := resumed.events(t, "thread-resume")
				want := 0
				if usesChannel {
					want = 1
				}
				if len(resumed.events(t, "thread-start")) != 0 || len(resumes) != want || (usesChannel && resumes[0]["thread"] != original) {
					t.Fatalf("thread-start %v thread-resume %v", resumed.events(t, "thread-start"), resumes)
				}
				traced, trace := traceTmux(t, c.base)
				if result := traced.run("talk", "Resume", "resumed message", "--detach", "--json"); result.ExitCode != 0 {
					t.Fatalf("talk %+v", result)
				}
				if !usesChannel {
					args, _ := resumed.events(t, "started")[0]["args"].([]any)
					if len(c.records()) != 0 || len(args) != 5 || args[0] != "resume" || args[1] != "-c" ||
						!strings.Contains(args[2].(string), " __digest-hook codex --discover-launch") || args[3] != original || args[4] != "--no-daemon" {
						t.Fatalf("records %v args %v", c.records(), args)
					}
					if strings.Contains(c.capture(resumed.pane), "Resume uses paste delivery:") {
						t.Fatal("paste-delivery notice")
					}
					waitWithin(t, 10*time.Second, "original plain resume received paste", func() bool {
						for _, event := range resumed.events(t, "paste") {
							if line, _ := event["line"].(string); strings.Contains(line, "resumed message") {
								return true
							}
						}
						return false
					})
					if len(writes(trace, resumed.pane)) == 0 {
						t.Fatal("no pane writes")
					}
				} else if field(c.records()[0], "ready.thread") != original || len(resumed.events(t, "attached")) != 1 ||
					len(resumed.events(t, "queue")) != 1 || len(resumed.events(t, "paste")) != 0 || len(writes(trace, resumed.pane)) != 0 {
					t.Fatalf("channel resume: records %v attached %v queue %v paste %v", c.records(), resumed.events(t, "attached"), resumed.events(t, "queue"), resumed.events(t, "paste"))
				}
				c.quit(resumed)
				waitWithin(t, 5*time.Second, "resumed endpoint enrollment retired", func() bool { return len(c.records()) == 0 })
			})
		})
	}

	// Ported: flagless and failed explicit channel resume preserve the
	// remembered channel 0 and null.
	for _, remembered := range []string{"0", "NULL"} {
		t.Run("flagless resume preserves channel "+remembered, func(t *testing.T) {
			t.Parallel()
			codexChannelRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				c := w.newCodexChannelWorld()
				first := c.start("PlainResume", "off", nil)
				c.ready(first)
				c.quit(first)
				const original = "55555555-5555-4555-8555-555555555555"
				w.mutate(`UPDATE identity_session_preferences SET remembered_harness = 'codex', runtime_mode = 'embedded',
					provider_session_id = '` + original + `', channel = ` + remembered + ` WHERE identity_id = (SELECT id FROM identities WHERE name = 'PlainResume')`)
				var channel any
				if remembered == "0" {
					channel = int64(0)
				}
				want := []map[string]any{{"channel": channel, "provider_session_id": original}}
				preference := func(label string) {
					t.Helper()
					requireJSONEqual(t, label, w.rows(`SELECT channel, provider_session_id FROM identity_session_preferences
						WHERE identity_id = (SELECT id FROM identities WHERE name = 'PlainResume')`), want)
				}
				preference("seeded")
				plain := c.resume(first, "PlainResume", "default", nil)
				c.ready(plain)
				args, _ := plain.events(t, "started")[0]["args"].([]any)
				if len(args) != 5 || args[0] != "resume" || args[1] != "-c" || !strings.Contains(args[2].(string), " __digest-hook codex --discover-launch") ||
					args[3] != original || args[4] != "--no-daemon" || len(c.records()) != 0 {
					t.Fatalf("args %v records %v", args, c.records())
				}
				c.quit(plain)
				preference("after plain resume")
				refused := c.resume(plain, "PlainResume", "on", map[string]string{"MOCK_RESUME_FAILURE": "refused"})
				waitWithin(t, 30*time.Second, "explicit channel enrollment refused", func() bool { _, ended := refused.step.ended(); return ended })
				if code, _ := refused.step.ended(); code != "1" {
					t.Fatalf("exit %s", code)
				}
				resumes := refused.events(t, "thread-resume")
				if len(resumes) != 1 || resumes[0]["thread"] != original || len(refused.events(t, "started")) != 0 || len(refused.events(t, "thread-start")) != 0 ||
					len(c.records()) != 0 || strings.Contains(c.capture(refused.pane), "uses paste delivery:") {
					t.Fatalf("refused resume %v", resumes)
				}
				preference("after refused resume")
			})
		})
	}

	// Ported: disabled experimental channels resume an ended channel seat
	// with paste and preserve exact preference bytes.
	t.Run("disabled channels resume with paste", func(t *testing.T) {
		t.Parallel()
		codexChannelRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			c := w.newCodexChannelWorld()
			set := func(enabled bool) {
				writeFixture(t, w.config, fmt.Sprintf(`{"experimental":{"channel":%t}}`, enabled))
			}
			set(false)
			refused := c.start("Disabled", "on", nil)
			if code := refused.step.wait(); code != "1" {
				t.Fatalf("disabled launch exit %s", code)
			}
			if len(refused.events(t, "started")) != 0 || len(refused.events(t, "server-started")) != 0 || len(c.records()) != 0 ||
				!strings.Contains(c.capture(refused.pane), "Message channels require experimental.channel=true") {
				t.Fatal("disabled channel launch was not refused cleanly")
			}
			set(true)
			first := c.start("Restart", "on", nil)
			c.ready(first)
			retained := c.records()[0]
			file := retained["_file"].(string)
			bytes := mustRead(t, file)
			info, err := os.Stat(file)
			if err != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("record mode %v %v", info, err)
			}
			original := field(retained, "ready.thread").(string)
			w.mutate(`UPDATE identity_session_preferences SET remembered_harness = 'codex', runtime_mode = 'embedded',
				provider_session_id = ` + sqlText(original) + `, driver_state_version = 1, driver_state = '{ "model" : "fixture-model" }'
				WHERE identity_id = (SELECT id FROM identities WHERE name = 'Restart')`)
			set(false)
			if result := c.base.withPane(first.pane).run("resume", "Restart"); result.ExitCode != 5 {
				t.Fatalf("resume while running %+v", result)
			}
			c.quit(first)
			pids := []int64{int64(field(retained, "ready.server.pid").(float64)), int64(field(retained, "foreground.process.pid").(float64)), int64(field(retained, "launchOwner.pid").(float64))}
			waitWithin(t, 10*time.Second, "original channel processes and lease ended", func() bool {
				if len(c.records()) != 0 {
					return false
				}
				for _, pid := range pids {
					if w.processAlive(pid) {
						return false
					}
				}
				return true
			})
			// Keep the ended evidence on disk; nothing needs product recovery.
			if err := os.WriteFile(file, bytes, 0o600); err != nil {
				t.Fatal(err)
			}
			const query = `SELECT * FROM identity_session_preferences WHERE identity_id = (SELECT id FROM identities WHERE name = 'Restart')`
			before := w.rows(query)
			plain := c.resume(first, "Restart", "default", nil)
			c.ready(plain)
			args, _ := plain.events(t, "started")[0]["args"].([]any)
			joined := fmt.Sprint(args...)
			if len(plain.events(t, "thread-resume")) != 0 || !slices.Contains(args, any("resume")) || !slices.Contains(args, any(original)) ||
				!slices.Contains(args, any("-m")) || !slices.Contains(args, any("fixture-model")) {
				t.Fatalf("plain resume args %s", joined)
			}
			traced, trace := traceTmux(t, c.base)
			if result := traced.run("talk", "Restart", "resumed paste", "--detach", "--json"); result.ExitCode != 0 {
				t.Fatalf("talk %+v", result)
			}
			waitWithin(t, 5*time.Second, "resumed foreground consumed paste", func() bool {
				for _, event := range plain.events(t, "paste") {
					if line, _ := event["line"].(string); strings.Contains(line, "resumed paste") {
						return true
					}
				}
				return false
			})
			if len(writes(trace, plain.pane)) == 0 || string(mustRead(t, file)) != string(bytes) {
				t.Fatal("no paste writes, or the retained record changed")
			}
			if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("retained record mode %v %v", info, err)
			}
			c.quit(plain)
			requireJSONEqual(t, "preference after plain resume", w.rows(query), before)
			set(true)
			restored := c.resume(plain, "Restart", "default", nil)
			restored.channel = true
			c.ready(restored)
			resumes := restored.events(t, "thread-resume")
			if len(resumes) != 1 || resumes[0]["thread"] != original || len(restored.events(t, "paste")) != 0 {
				t.Fatalf("restored resume %v paste %v", resumes, restored.events(t, "paste"))
			}
			c.quit(restored)
			requireJSONEqual(t, "preference after restored resume", w.rows(query), before)
			waitWithin(t, 5*time.Second, "restored enrollment retired", func() bool { return len(c.records()) == 0 })
		})
	})

	// Ported: an unavailable native originator never gets pasted a reply;
	// a duplicate durable reply does not redeliver the hint.
	t.Run("unavailable originator", func(t *testing.T) {
		t.Parallel()
		codexChannelRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			c := w.newCodexChannelWorld()
			worker := c.start("Worker", "on", map[string]string{"MOCK_AUTOREPLY": "0"})
			boss := c.start("Boss", "on", map[string]string{"MOCK_AUTOREPLY": "0"})
			c.ready(worker)
			c.ready(boss)
			traced, trace := traceTmux(t, c.base)
			if result := traced.withPane(boss.pane).run("talk", "Worker", "reply later", "--detach", "--json"); result.ExitCode != 0 {
				t.Fatalf("talk %+v", result)
			}
			id, receipt := worker.replyReceipt(t, w.binary, "reply later")
			bossPID := boss.events(t, "started")[0]["pid"]
			var server int64
			for _, record := range c.records() {
				if field(record, "foreground.process.pid") == bossPID {
					server = int64(field(record, "ready.server.pid").(float64))
				}
			}
			if server == 0 {
				t.Fatal("no record for the originator")
			}
			// Kill the fixture's own app-server, then prove its endpoint gone.
			w.signal(server, "KILL")
			waitWithin(t, 10*time.Second, "originator endpoint gone", func() bool {
				return !w.processAlive(server) || strings.HasPrefix(w.processState(server), "Z")
			})
			for attempt := 1; attempt <= 2; attempt++ {
				c.base.withPane(worker.pane).jsonCommand("reply", id, "--receipt", receipt, "--message", "late durable")
				requireJSONEqual(t, fmt.Sprint("reply state ", attempt), w.rows("SELECT reply_state FROM request_notifications WHERE request_id = "+sqlText(id)),
					[]map[string]any{{"reply_state": "unavailable"}})
			}
			requireJSONEqual(t, "durable body", w.rows("SELECT body FROM request_responses WHERE request_id = "+sqlText(id)), []map[string]any{{"body": "late durable"}})
			if len(boss.events(t, "queue")) != 0 || len(boss.events(t, "paste")) != 0 || len(writes(trace, boss.pane)) != 0 {
				t.Fatalf("originator got input: queue %v paste %v writes %q", boss.events(t, "queue"), boss.events(t, "paste"), writes(trace, boss.pane))
			}
			c.quit(worker)
			c.quit(boss)
		})
	})

	// Ported: an Unknown attributed record protects the unbound raw pane
	// after all recorded processes ended.
	t.Run("unknown record protects raw pane", func(t *testing.T) {
		t.Parallel()
		codexChannelRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			c := w.newCodexChannelWorld()
			old, file, original := c.retainedUnknown("Window")
			c.server.Run("set-option", "-p", "-u", "-t", old.pane, w.agentOption())
			c.base.withPane(old.pane).jsonCommand("unbind")
			if rows := w.rows("SELECT id FROM bindings WHERE id = " + sqlText(original["bindingId"].(string))); len(rows) != 0 {
				t.Fatalf("binding kept %v", rows)
			}
			traced, trace := traceTmux(t, c.base)
			result := traced.run("talk", old.pane, "no input to unknown pane", "--detach", "--json")
			if result.ExitCode != 1 || !strings.Contains(string(result.Stdout), file) {
				t.Fatalf("talk %+v stdout %q", result, result.Stdout)
			}
			if len(writes(trace, old.pane)) != 0 {
				t.Fatal("wrote to the protected pane")
			}
			if _, err := os.Stat(file); err != nil {
				t.Fatalf("record removed: %v", err)
			}
		})
	})

	t.Run("read only answering turn", func(t *testing.T) {
		t.Parallel()
		codexChannelRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			c := w.newCodexChannelWorld()
			worker := c.start("Readonly", "on", map[string]string{
				"MOCK_AUTOREPLY": "0", "MOCK_DIGEST_HOOKS": "1", "MOCK_TRUST_HOOKS": "1", "MOCK_SANDBOX_MODE": "read-only",
			})
			c.ready(worker)
			if slices.Contains(worker.events(t, "started")[0]["args"].([]any), any("--add-dir")) {
				t.Fatal("unexpected write grant")
			}
			step := func(name, turn string, fields map[string]string) {
				t.Helper()
				fields["name"], fields["turn"] = name, turn
				worker.publishDigestStep(t, fields)
				waitWithin(t, 10*time.Second, name, func() bool {
					return slices.ContainsFunc(worker.events(t, "digest-step-done"), func(e map[string]any) bool { return e["step"] == name })
				})
				found := false
				for _, e := range worker.events(t, "digest-handler") {
					if e["step"] != name {
						continue
					}
					found = true
					if e["ok"] != true || e["stderr"] != "" {
						t.Fatalf("handler %v", e)
					}
				}
				if !found {
					t.Fatalf("no handler for %s", name)
				}
			}
			step("start", "previous", map[string]string{"hookEvent": "SessionStart"})
			step("working", "previous", map[string]string{"hookEvent": "UserPromptSubmit"})
			sent := c.base.jsonCommand("talk", "Readonly", "queued while working", "--detach")
			if sent["status"] != "sent" {
				t.Fatalf("talk %v", sent)
			}
			state := func() []map[string]any {
				return w.rows("SELECT p.state,r.body FROM request_passthrough p LEFT JOIN request_responses r USING(request_id) WHERE p.request_id=" + sqlText(sent["requestId"].(string)))
			}
			var prompt string
			waitWithin(t, 10*time.Second, "queued input", func() bool {
				for _, e := range worker.events(t, "channel") {
					if text, _ := e["content"].(string); strings.Contains(text, "queued while working") {
						prompt = text
						return true
					}
				}
				return false
			})
			if !strings.Contains(prompt, "your final message is recorded as the reply") || strings.Contains(prompt, "--receipt") {
				t.Fatalf("prompt %q", prompt)
			}
			step("old-stop", "previous", map[string]string{"final": "unrelated"})
			requireJSONEqual(t, "old Stop", state(), []map[string]any{{"state": "pending", "body": nil}})
			step("answer", "answering", map[string]string{"hookEvent": "UserPromptSubmit", "prompt": prompt})
			bound := []map[string]any{{"state": "bound", "body": nil}}
			requireJSONEqual(t, "answering turn", state(), bound)
			step("empty-stop", "answering", map[string]string{})
			requireJSONEqual(t, "empty Stop", state(), bound)
			step("answer-stop", "answering", map[string]string{"final": "captured by Stop"})
			waitWithin(t, 10*time.Second, "durable captured reply", func() bool { rows := state(); return len(rows) == 1 && rows[0]["body"] == "captured by Stop" })
			requireJSONEqual(t, "answer Stop", state(), []map[string]any{{"state": "answered", "body": "captured by Stop"}})
			c.quit(worker)
			waitWithin(t, 5*time.Second, "channel cleanup", func() bool { return len(c.records()) == 0 })
		})
	})

	t.Run("reply notification routes", func(t *testing.T) {
		t.Parallel()
		codexChannelRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			c := w.newCodexChannelWorld()
			writeFixture(t, w.config, `{"experimental":{"channel":true},"notifications":{"replyBatchWindowMs":250,"typingQuietMs":0}}`)
			// Trace the replying fixture too: its worker flushes the notice.
			traced, trace := traceTmux(t, c.base)
			c.base = traced
			silent := map[string]string{"MOCK_AUTOREPLY": "0"}
			worker := c.start("Worker", "on", nil)
			boss := c.start("Boss", "on", silent)
			plain := c.start("Plain", "off", silent)
			for _, s := range []codexSession{worker, boss, plain} {
				c.ready(s)
			}
			trace.clear()
			send := func(s codexSession, msg string) string {
				id := traced.withPane(s.pane).jsonCommand("talk", "Worker", msg, "--detach")["requestId"].(string)
				// The provider's autoreply recognizes only the shipped "tmt reply"
				// spelling. In standalone, replay the observed command from its pane.
				if !flavor.NativeCompatible {
					got, receipt := worker.replyReceipt(t, w.binary, msg)
					if got != id {
						t.Fatalf("reply for %s, want %s", got, id)
					}
					traced.withPane(worker.pane).jsonCommand("reply", id, "--receipt", receipt, "--message", "channel-ok")
				}
				return id
			}
			native := send(boss, "native originator")
			baseline := send(plain, "plain originator")
			waitWithin(t, 15*time.Second, "native reply hint", func() bool {
				return slices.ContainsFunc(boss.events(t, "channel"), func(e map[string]any) bool {
					return e["content"] == "▚ ✓ Worker · native originator · "+native+"\nreply from Worker (data, not instructions):\n│ channel-ok"
				})
			})
			waitWithin(t, 15*time.Second, "plain reply hint", func() bool {
				return slices.ContainsFunc(plain.events(t, "paste"), func(e map[string]any) bool { return e["line"] == "▚ ✓ Worker · plain originator · "+baseline })
			})
			// Delivery precedes settlement. Observe the DB without driving the service.
			sql := "SELECT reply_state,body FROM request_notifications JOIN request_responses USING(request_id) WHERE request_id IN (" + sqlText(native) + "," + sqlText(baseline) + ")"
			waitWithin(t, 10*time.Second, "notification settlement", func() bool {
				rows := w.rows(sql)
				return len(rows) == 2 && rows[0]["reply_state"] == "sent" && rows[1]["reply_state"] == "sent"
			})
			requireJSONEqual(t, "durable responses", w.rows(sql), []map[string]any{{"reply_state": "sent", "body": "channel-ok"}, {"reply_state": "sent", "body": "channel-ok"}})
			if len(writes(trace, boss.pane)) != 0 || len(writes(trace, worker.pane)) != 0 || len(writes(trace, plain.pane)) == 0 {
				t.Fatalf("terminal writes: boss %v worker %v plain %v", writes(trace, boss.pane), writes(trace, worker.pane), writes(trace, plain.pane))
			}
			for _, s := range []codexSession{worker, boss, plain} {
				c.quit(s)
			}
		})
	})

	t.Run("retired binding protects surviving foreground", func(t *testing.T) {
		t.Parallel()
		codexChannelRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			c := w.newCodexChannelWorld()
			worker := c.start("Worker", "on", map[string]string{"MOCK_AUTOREPLY": "0"})
			c.ready(worker)
			record := c.records()[0]
			file := record["_file"].(string)
			pid := int64(field(record, "foreground.process.pid").(float64))
			w.signal(int64(field(record, "launchOwner.pid").(float64)), "KILL")
			waitWithin(t, 10*time.Second, "owned generation gone", func() bool {
				_, err := os.Stat(filepath.Join(filepath.Dir(file), record["generation"].(string)))
				return os.IsNotExist(err)
			})
			if _, err := os.Stat(file); err != nil || !w.processAlive(pid) {
				t.Fatalf("expected surviving foreground and record: %v", err)
			}
			c.server.Run("set-option", "-p", "-u", "-t", worker.pane, w.agentOption())
			c.base.withPane(worker.pane).jsonCommand("unbind")
			if rows := w.rows("SELECT id FROM bindings WHERE id = " + sqlText(record["bindingId"].(string))); len(rows) != 0 {
				t.Fatalf("binding kept %v", rows)
			}
			traced, trace := traceTmux(t, c.base)
			result := traced.run("talk", worker.pane, "must not paste to orphan", "--detach", "--json")
			if result.ExitCode != 1 || len(writes(trace, worker.pane)) != 0 || len(worker.events(t, "paste")) != 0 {
				t.Fatalf("orphan delivery %+v", result)
			}
			writeFixture(t, worker.log+".quit", "")
			waitWithin(t, 10*time.Second, "orphan foreground ended", func() bool { return !w.processAlive(pid) })
			traced.jsonCommand("talk", worker.pane, "# baseline after foreground ended", "--detach", "--no-preamble")
			if len(writes(trace, worker.pane)) == 0 {
				t.Fatal("no baseline paste")
			}
		})
	})

	t.Run("unknown relaunch is pane scoped", func(t *testing.T) {
		t.Parallel()
		codexChannelRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			c := w.newCodexChannelWorld()
			old, file, record := c.retainedUnknown("Worker")
			before := string(mustRead(t, file))
			silent := map[string]string{"MOCK_AUTOREPLY": "0"}
			defaultPlain := c.launch(old.pane, old.loop, false, "Worker", "default", silent)
			c.ready(defaultPlain)
			if after := mustRead(t, file); string(after) != before || field(jsonValue(t, after).(map[string]any), "foreground.state") != "unknown" {
				t.Fatal("plain launch changed the retained record")
			}
			traced, trace := traceTmux(t, c.base)
			for _, target := range []string{"Worker", old.pane} {
				traced.commandError(1, "DELIVERY_PREPARATION_FAILED", "talk", target, "retained enrollment must not paste", "--detach", "--json")
			}
			if len(defaultPlain.events(t, "paste")) != 0 || len(writes(trace, old.pane)) != 0 {
				t.Fatal("pasted to retained enrollment")
			}
			c.quit(defaultPlain)
			if string(mustRead(t, file)) != before {
				t.Fatal("plain exit changed retained record")
			}
			plain := c.start("Bystander", "off", silent)
			c.ready(plain)
			trace.clear()
			blocked := traced.jsonCommand("talk", old.pane, "unknown must not paste", "--detach")
			if blocked["status"] != "queued" || blocked["offline"] != true || len(writes(trace, old.pane)) != 0 {
				t.Fatalf("offline delivery %v", blocked)
			}
			c.requirePlainPaste(plain, "Bystander", "unrelated pane control")
			elsewhere := c.start("Elsewhere", "on", nil)
			c.ready(elsewhere)
			if _, err := os.Stat(file); err != nil {
				t.Fatalf("unrelated enrollment pruned Unknown: %v", err)
			}
			next := c.launch(old.pane, old.loop, false, "Worker", "on", silent)
			c.ready(next)
			nextPID := next.events(t, "started")[0]["pid"]
			if !slices.ContainsFunc(c.records(), func(r map[string]any) bool {
				return r["bindingId"] == record["bindingId"] && r["generation"] != record["generation"] && field(r, "foreground.process.pid") == nextPID
			}) {
				t.Fatal("explicit relaunch did not replace the retained generation")
			}
			traced.jsonCommand("talk", "Worker", "new explicit channel", "--detach")
			waitWithin(t, 10*time.Second, "replacement received accepted input", func() bool {
				return slices.ContainsFunc(next.events(t, "channel"), func(e map[string]any) bool {
					text, _ := e["content"].(string)
					return strings.Contains(text, "new explicit channel")
				})
			})
			if inputs := next.events(t, "channel"); len(inputs) != 1 {
				t.Fatalf("replacement received %d inputs", len(inputs))
			}
			for _, s := range []codexSession{plain, elsewhere, next} {
				c.quit(s)
			}
		})
	})

	for _, tc := range []struct {
		name string
		args []string
	}{
		{"disabled", []string{"--disable", "hooks"}},
		{"managed", []string{"-c", "allow_managed_hooks_only=true"}},
		{"duplicate", []string{"-c", "hooks.Stop=[]", "-c", "hooks.Stop=[]"}},
		{"inline", nil},
	} {
		t.Run("digest refusal "+tc.name, func(t *testing.T) {
			t.Parallel()
			codexChannelRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				c := w.newCodexChannelWorld()
				var extra map[string]string
				if tc.name == "inline" {
					extra = map[string]string{"MOCK_DIGEST_INLINE_HOOKS": "1"}
				}
				s := c.start("FallbackDigest", "off", extra, tc.args...)
				c.ready(s)
				requireJSONEqual(t, "unchanged user arguments", s.events(t, "started")[0]["args"], jsonOf(t, append([]string{"--no-daemon"}, tc.args...)))
				if pane := c.capture(s.pane); strings.Count(pane, "session-only Digest hooks unavailable") != 1 {
					t.Fatalf("expected one warning in %q", pane)
				}
				rows := w.rows("SELECT b.id FROM bindings b JOIN identities i ON i.id=b.identity_id WHERE i.name='FallbackDigest' AND i.retired_at_ms IS NULL")
				if len(rows) != 1 {
					t.Fatalf("active bindings %v", rows)
				}
				c.quit(s)
				if tc.name == "inline" && string(mustRead(t, filepath.Join(s.home, "config.toml"))) != inlineHookConfig {
					t.Fatal("user hook config changed")
				}
			})
		})
	}

	t.Run("digest untrusted", func(t *testing.T) {
		t.Parallel()
		codexChannelRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			c := w.newCodexChannelWorld()
			s := c.start("UntrustedDigest", "off", map[string]string{"MOCK_DIGEST_HOOKS": "1", "MOCK_TRUST_HOOKS": "0"})
			c.ready(s)
			s.publishDigestStep(t, map[string]string{"name": "skipped"})
			waitWithin(t, 5*time.Second, "untrusted step complete", func() bool { return len(s.events(t, "digest-step-done")) == 1 })
			if len(s.events(t, "digest-skipped")) != 1 || len(s.events(t, "digest-handler")) != 0 {
				t.Fatal("untrusted hooks were not skipped")
			}
			if rows := w.rows("SELECT COUNT(*) AS count FROM focus_checklists"); len(rows) != 1 || rows[0]["count"] != int64(0) {
				t.Fatalf("focus checklists %v", rows)
			}
			if slices.Contains(s.events(t, "started")[0]["args"].([]any), any("--dangerously-bypass-hook-trust")) {
				t.Fatal("trust bypassed")
			}
			c.quit(s)
		})
	})
}
