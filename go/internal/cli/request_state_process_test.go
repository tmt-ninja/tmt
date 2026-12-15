package cli

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// runningCLI is one CLI process started in the background, so a test can
// interrupt it as the e2e runCliProcess kill does.
type runningCLI struct {
	t              *testing.T
	cmd            *exec.Cmd
	stdout, stderr bytes.Buffer
	done           chan struct{}
}

func (w *cliProcessWorld) startCLI(args ...string) *runningCLI {
	w.t.Helper()
	env := make([]string, 0, len(w.env))
	for key, value := range w.env {
		env = append(env, key+"="+value)
	}
	slices.Sort(env)
	run := &runningCLI{t: w.t, done: make(chan struct{})}
	cmd := exec.CommandContext(w.ctx, w.executable, args...)
	cmd.Env, cmd.Dir, cmd.Stdout, cmd.Stderr = env, w.sandbox, &run.stdout, &run.stderr
	if err := clitest.Start(cmd); err != nil {
		w.t.Fatal(err)
	}
	run.cmd = cmd
	go func() {
		_ = run.cmd.Wait()
		close(run.done)
	}()
	w.t.Cleanup(func() {
		_ = run.cmd.Process.Kill()
		<-run.done
	})
	return run
}

func (r *runningCLI) interrupt() {
	r.t.Helper()
	if err := r.cmd.Process.Signal(os.Interrupt); err != nil {
		r.t.Fatal(err)
	}
}

// wait returns the exit code and the single JSON document on stdout.
func (r *runningCLI) wait() (int, map[string]any) {
	r.t.Helper()
	<-r.done
	var doc map[string]any
	if err := json.Unmarshal(r.stdout.Bytes(), &doc); err != nil || r.stderr.Len() != 0 {
		r.t.Fatalf("exit %d stdout %q stderr %q (%v)", r.cmd.ProcessState.ExitCode(), r.stdout.Bytes(), r.stderr.Bytes(), err)
	}
	return r.cmd.ProcessState.ExitCode(), doc
}

// catCaller is paneCaller whose pane runs cat: delivered requests stay
// visible input, as with the e2e silent mock agent, and are never run as
// shell commands.
func (w *cliProcessWorld) catCaller() (*cliProcessWorld, *tmuxtest.Server) {
	w.t.Helper()
	caller, server := w.paneCaller()
	pane := caller.env["TMUX_PANE"]
	server.Run("send-keys", "-t", pane, "-l", "exec cat")
	server.Run("send-keys", "-t", pane, "Enter")
	waitForPrivateFake(w.t, w.ctx, func() (bool, error) {
		return strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{pane_current_command}")) == "cat", nil
	})
	return caller, server
}

func (w *cliProcessWorld) liveAttempts() []map[string]any {
	w.t.Helper()
	return w.rows(`SELECT request_id, status, route_kind, wake_state, wait_active, originator_identity_id,
		recipient_identity_id, server_id, socket_path, pane_pid FROM request_attempts ORDER BY request_id`)
}

func (w *cliProcessWorld) waitAttempts(ready func([]map[string]any) bool) []map[string]any {
	w.t.Helper()
	var rows []map[string]any
	waitForPrivateFake(w.t, w.ctx, func() (bool, error) {
		rows = w.liveAttempts()
		return ready(rows), nil
	})
	return rows
}

func attemptOf(t *testing.T, rows []map[string]any, requestID string) map[string]any {
	t.Helper()
	for _, row := range rows {
		if row["request_id"] == requestID {
			return row
		}
	}
	t.Fatalf("no attempt %s in %v", requestID, rows)
	return nil
}

func countRows(rows []map[string]any, match func(map[string]any) bool) int {
	n := 0
	for _, row := range rows {
		if match(row) {
			n++
		}
	}
	return n
}

// Ported: transactional live request bookkeeping (request-state.e2e).
func TestRequestStateProcess(t *testing.T) {
	t.Parallel()
	// Ported: keeps overlapping same-pane waits independent through timeout
	// and interruption.
	t.Run("overlapping same-pane waits", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, _ := w.catCaller()
			pane := caller.env["TMUX_PANE"]
			caller.jsonCommand("name", "Receiver")
			legacy := filepath.Join(w.root, "state.json")
			const legacyBytes = `{"requests":{"%0":{"id":"old"}},"future":{"keep":true}}` + "\n"
			writeFixture(t, legacy, legacyBytes)
			first := caller.startCLI("--json", "talk", "Receiver", "first independent wait", "--timeout", "4")
			w.waitAttempts(func(rows []map[string]any) bool { return len(rows) == 1 })
			second := caller.startCLI("--json", "talk", pane, "second independent wait", "--timeout", "20")
			before := w.waitAttempts(func(rows []map[string]any) bool {
				return countRows(rows, func(row map[string]any) bool { return row["wait_active"] == int64(1) && row["wake_state"] == "sent" }) == 2
			})
			if len(before) != 2 || before[0]["request_id"] == before[1]["request_id"] {
				t.Fatalf("attempts %v", before)
			}
			for _, row := range before {
				if row["route_kind"] != "inbox" || row["status"] != "queued" || row["recipient_identity_id"] == nil ||
					row["recipient_identity_id"] != row["originator_identity_id"] {
					t.Fatalf("attempt %v", row)
				}
			}
			code, timedOut := first.wait()
			firstID, _ := timedOut["requestId"].(string)
			if message, _ := field(timedOut, "error.message").(string); code != 4 || timedOut["status"] != "timeout" ||
				field(timedOut, "error.code") != "TIMEOUT" || !strings.Contains(message, "Timed out") || timedOut["pane"] != pane {
				t.Fatalf("first exit %d %v", code, timedOut)
			}
			if _, has := timedOut["partialResponse"]; has {
				t.Fatalf("partial response %v", timedOut)
			}
			afterFirst := w.liveAttempts()
			requireSubset(t, attemptOf(t, afterFirst, firstID), map[string]any{"wait_active": int64(0), "status": "queued", "wake_state": "sent"})
			var secondID string
			for _, row := range afterFirst {
				if row["request_id"] != firstID {
					secondID = row["request_id"].(string)
				}
			}
			requireSubset(t, attemptOf(t, afterFirst, secondID), map[string]any{"wait_active": int64(1), "status": "queued", "wake_state": "sent"})
			second.interrupt()
			if code, doc := second.wait(); code != 1 || field(doc, "error.code") != "INTERRUPTED" || doc["requestId"] != secondID {
				t.Fatalf("second exit %d %v", code, doc)
			}
			final := w.liveAttempts()
			if len(final) != 2 || countRows(final, func(row map[string]any) bool {
				return row["wait_active"] == int64(0) && row["status"] == "queued" && row["wake_state"] == "sent"
			}) != 2 {
				t.Fatalf("final attempts %v", final)
			}
			if got := string(mustRead(t, legacy)); got != legacyBytes {
				t.Fatalf("legacy state rewritten: %q", got)
			}
		})
	})

	// Ported: separates identical pane IDs on two private servers sharing
	// one database.
	t.Run("identical pane IDs on two servers", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			one, oneServer := w.catCaller()
			two, twoServer := w.catCaller()
			pane := one.env["TMUX_PANE"]
			if two.env["TMUX_PANE"] != pane {
				t.Fatalf("panes %s and %s", pane, two.env["TMUX_PANE"])
			}
			// The shared store exists before either unbound sender races to
			// create it. Unbound direct-pane routes keep endpoint fencing.
			w.jsonCommand("identity", "list")
			first := one.startCLI("--json", "talk", pane, "server one wait", "--timeout", "20")
			w.waitAttempts(func(rows []map[string]any) bool { return len(rows) == 1 && rows[0]["wait_active"] == int64(1) })
			firstID := w.liveAttempts()[0]["request_id"].(string)
			second := two.startCLI("--json", "talk", pane, "server two wait", "--timeout", "20")
			rows := w.waitAttempts(func(rows []map[string]any) bool {
				return countRows(rows, func(row map[string]any) bool { return row["wait_active"] == int64(1) }) == 2
			})
			if len(rows) != 2 || rows[0]["server_id"] == rows[1]["server_id"] || rows[0]["socket_path"] == rows[1]["socket_path"] {
				t.Fatalf("attempts %v", rows)
			}
			panePID := func(server *tmuxtest.Server) int64 {
				var pid int64
				if err := json.Unmarshal([]byte(strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{pane_pid}"))), &pid); err != nil {
					t.Fatal(err)
				}
				return pid
			}
			requireSubset(t, attemptOf(t, rows, firstID), map[string]any{"pane_pid": panePID(oneServer), "socket_path": oneServer.Socket})
			var secondID string
			for _, row := range rows {
				if row["request_id"] != firstID {
					secondID = row["request_id"].(string)
				}
			}
			requireSubset(t, attemptOf(t, rows, secondID), map[string]any{"pane_pid": panePID(twoServer), "socket_path": twoServer.Socket})
			first.interrupt()
			if code, _ := first.wait(); code != 1 {
				t.Fatalf("first exit %d", code)
			}
			if got := attemptOf(t, w.liveAttempts(), secondID)["wait_active"]; got != int64(1) {
				t.Fatalf("second wait_active %v", got)
			}
			second.interrupt()
			if code, _ := second.wait(); code != 1 {
				t.Fatalf("second exit %d", code)
			}
			if final := w.liveAttempts(); countRows(final, func(row map[string]any) bool { return row["wait_active"] == int64(0) }) != 2 {
				t.Fatalf("final attempts %v", final)
			}
		})
	})

	// Ported: consumes uncertain submit cadence once and preserves the next
	// actual payload.
	t.Run("uncertain submit cadence", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, agent := talkWorld(t, w, nil)
			bound := *caller
			bound.env = maps.Clone(caller.env)
			bound.env["TMUX_PANE"] = agent.pane
			id := bound.jsonCommand("name", "Receiver")["id"].(string)
			bound.jsonCommand("preamble", "set", "Receiver", "Review carefully.")
			bound.jsonCommand("config", "set", "preambleEvery", "3")
			traced, trace := traceTmux(t, bound.outside())
			traced.env["TMT_TEST_TRANSPORT_FAULT"] = "submit"
			uncertain := traced.run("talk", "RECEIVER", "uncertain first input", "--timeout", "8", "--json")
			doc := w.documentOf(uncertain, nil)
			if uncertain.ExitCode != 1 || len(uncertain.Stderr) != 0 || field(doc, "error.code") != "DELIVERY_UNCERTAIN" || field(doc, "error.stage") != "submit" {
				t.Fatalf("uncertain %+v %v", uncertain, doc)
			}
			first := agent.requestFor("[SYSTEM: Review carefully.]\nuncertain first input")
			agent.waitEvent("submitted", first)
			attempts := w.talkAttempts()
			if len(attempts) != 1 {
				t.Fatalf("attempts %v", attempts)
			}
			requireSubset(t, attempts[0], map[string]any{"request_id": first, "status": "queued", "route_kind": "inbox",
				"wake_state": "uncertain", "wait_active": int64(0), "inject_preamble": int64(1)})
			if got := w.preambleCount(id); got != int64(1) {
				t.Fatalf("cadence %v", got)
			}
			next := bound.jsonCommand("talk", agent.pane, "second actual input", "--timeout", "8")
			nextID := next["requestId"].(string)
			if next["status"] != "completed" || agent.file(nextID+".message") != "second actual input" {
				t.Fatalf("next %v, delivered %q", next, agent.file(nextID+".message"))
			}
			agent.waitEvent("submitted", nextID)
			if got := w.preambleCount(id); got != int64(2) {
				t.Fatalf("cadence %v", got)
			}
			requireSubset(t, attemptOf(t, w.talkAttempts(), nextID), map[string]any{"status": "queued", "route_kind": "inbox",
				"wake_state": "sent", "wait_active": int64(0), "inject_preamble": int64(0)})
			if n := strings.Count(agent.file("events"), "request "); n != 2 {
				t.Fatalf("requests %d: %q", n, agent.events())
			}
			submits := 0
			for _, line := range trace.invocations() {
				if name, args, _ := strings.Cut(line, "\t"); name == "send-keys" && strings.HasSuffix(args, " Enter") {
					submits++
				}
			}
			if submits != 1 {
				t.Fatalf("submits %d in %q", submits, trace.invocations())
			}
		})
	})
}
