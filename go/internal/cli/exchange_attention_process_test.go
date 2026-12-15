//go:build darwin || linux

package cli

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// processHasOpenFile reports whether pid holds file open: /proc on Linux,
// lsof on macOS (the e2e harness read /proc).
func (w *cliProcessWorld) processHasOpenFile(pid int, file string) bool {
	w.t.Helper()
	want, err := filepath.EvalSymlinks(file)
	if err != nil {
		return false
	}
	if runtime.GOOS == "linux" {
		dir := "/proc/" + strconv.Itoa(pid) + "/fd"
		entries, err := os.ReadDir(dir)
		if err != nil {
			return false
		}
		for _, entry := range entries {
			if target, err := os.Readlink(filepath.Join(dir, entry.Name())); err == nil && target == want {
				return true
			}
		}
		return false
	}
	env := make([]string, 0, len(w.env))
	for _, key := range slices.Sorted(maps.Keys(w.env)) {
		env = append(env, key+"="+w.env[key])
	}
	res, err := clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: "/usr/sbin/lsof", Args: []string{"-n", "-P", "-Fn", "-p", strconv.Itoa(pid)},
		Dir: w.sandbox, Env: env, Timeout: 5 * time.Second, MaxOut: 1 << 20})
	if err != nil {
		return false
	}
	for line := range strings.SplitSeq(string(res.Stdout), "\n") {
		if name, ok := strings.CutPrefix(line, "n"); ok {
			if resolved, err := filepath.EvalSymlinks(name); err == nil && resolved == want {
				return true
			}
		}
	}
	return false
}

// waitListening waits until the listener process holds the database open.
func (w *cliProcessWorld) waitListening(listener *runningCLI) {
	w.t.Helper()
	waitForPrivateFake(w.t, w.t.Context(), func() (bool, error) {
		select {
		case <-listener.done:
			w.t.Fatalf("listener exited early: %q %q", listener.stdout.String(), listener.stderr.String())
		default:
		}
		return w.processHasOpenFile(listener.cmd.Process.Pid, w.database), nil
	})
}

func (w *cliProcessWorld) createdPublicIdentity(name string) map[string]any {
	w.t.Helper()
	created := w.jsonCommand("identity", "create", name)
	if created["created"] != true {
		w.t.Fatalf("create %v", created)
	}
	return created["identity"].(map[string]any)
}

func (w *cliProcessWorld) listenOnce(identity string) map[string]any {
	w.t.Helper()
	return w.jsonCommand("x", "listen", "--identity", identity, "--timeout", "1s", "--debounce", "1ms")
}

// Ported: Exchange attention through the real tmux fixture
// (exchange-attention.e2e).
func TestExchangeAttentionProcess(t *testing.T) {
	t.Parallel()
	// Ported: ackall works before any list, late finals reopen attention, and
	// explicit/implicit identity access survives rebind.
	t.Run("late final and rebind", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, _ := w.agentWorld(map[string]string{"MOCK_GATE": "1"})
			alice := w.createdPublicIdentity("Alice")
			w.calibrateTripwire()
			const message = "late attention final"
			detached := caller.jsonCommand("talk", self.pane, message, "--identity", "alice", "--no-preamble", "--detach")
			id, _ := detached["requestId"].(string)
			if detached["status"] != "sent" || !requestIDShape.MatchString(id) {
				t.Fatalf("talk %v", detached)
			}
			self.waitEvent("request", id)
			// Deliberately the first exchange read: ackall uses only the
			// identity watermark.
			acked := w.jsonCommand("x", "ackall", "--identity", "alice")
			if through, _ := acked["acknowledgedThrough"].(float64); through <= 0 {
				t.Fatalf("ackall %v", acked)
			}
			requireJSONEqual(t, "ackall identity", acked["identity"], alice)

			const global, local = "{ malformed exchange config", "{ malformed local exchange config"
			localFile := w.workspaceFile(w.sandbox)
			malformed := func() {
				writeFixture(t, w.config, global)
				writeFixture(t, localFile, local)
			}
			requireMalformed := func() {
				t.Helper()
				if string(mustRead(t, w.config)) != global || string(mustRead(t, localFile)) != local {
					t.Fatal("malformed settings were rewritten")
				}
			}
			malformed()
			self.release(id + ".release")
			self.waitEvent("submitted", id)
			body := "mock-agent response: " + message
			if self.file(id+".body") != body {
				t.Fatalf("body %q", self.file(id+".body"))
			}
			reopened := w.jsonCommand("x", "list", "--identity", "alice")
			items, _ := reopened["items"].([]any)
			if len(items) != 1 {
				t.Fatalf("reopened %v", reopened)
			}
			requireJSONEqual(t, "list identity", reopened["identity"], alice)
			item := items[0].(map[string]any)
			requireSubset(t, item, map[string]any{"requestId": id, "acknowledged": false})
			final := item["final"].(map[string]any)
			requireNumbers(t, "final", final, "submittedAtMs", "expiresAtMs")
			requireJSONEqual(t, "list final", final, map[string]any{"status": "retained", "bodyBytes": float64(len(body)),
				"submittedAtMs": final["submittedAtMs"], "expiresAtMs": final["expiresAtMs"]})
			encoded, _ := json.Marshal(reopened)
			if strings.Contains(string(encoded), "attemptId") || strings.Contains(string(encoded), "socketPath") {
				t.Fatalf("list leaks internals: %s", encoded)
			}
			shown := w.jsonCommand("x", "show", id, "--identity", "alice")
			requireJSONEqual(t, "show identity", shown["identity"], alice)
			shownFinal := field(shown, "exchange.final").(map[string]any)
			requireNumbers(t, "shown final", shownFinal, "submittedAtMs", "expiresAtMs")
			requireJSONEqual(t, "show final", shownFinal, map[string]any{"status": "retained", "response": body, "bodyBytes": float64(len(body)),
				"submittedAtMs": shownFinal["submittedAtMs"], "expiresAtMs": shownFinal["expiresAtMs"]})
			w.jsonCommand("result", id)
			flow := w.jsonCommand("x", "flow")
			var rows []map[string]any
			for _, raw := range flow["rows"].([]any) {
				row := raw.(map[string]any)
				rows = append(rows, map[string]any{"kind": row["kind"], "count": row["count"], "bytes": row["bytes"]})
			}
			slices.SortFunc(rows, func(a, b map[string]any) int { return strings.Compare(a["kind"].(string), b["kind"].(string)) })
			requireJSONEqual(t, "flow", rows, []map[string]any{
				{"kind": "ack", "count": float64(1), "bytes": float64(0)},
				{"kind": "reply", "count": float64(1), "bytes": float64(len(body))},
				{"kind": "result", "count": float64(1), "bytes": float64(0)},
				{"kind": "talk", "count": float64(1), "bytes": float64(len(message))},
			})
			if encoded, _ := json.Marshal(flow); strings.Contains(string(encoded), message) || strings.Contains(string(encoded), id) {
				t.Fatalf("flow leaks content: %s", encoded)
			}
			w.requireNoTmux()

			// Binding validates badge settings: repair them for that operation
			// only, then restore the malformed files before each implicit read.
			bind := func(binder *cliProcessWorld, name, pane string) {
				t.Helper()
				requireMalformed()
				writeFixture(t, w.config, "{}")
				writeFixture(t, localFile, "{}")
				requireJSONEqual(t, "bind "+name, binder.jsonCommand("name", name), map[string]any{"bound": true,
					"session": map[string]any{"unbound": nil}, "id": alice["id"], "lifetime": "saved", "name": "Alice", "pane": pane})
				malformed()
			}
			bind(caller, "Alice", self.pane)
			found := false
			for _, raw := range caller.jsonCommand("x", "list")["items"].([]any) {
				found = found || raw.(map[string]any)["requestId"] == id
			}
			if !found {
				t.Fatal("implicit list lost the exchange")
			}
			server := self.server
			server.Run("kill-server")
			server.Run("-f", "/dev/null", "new-session", "-d", "-s", "t", "-x", "120", "-y", "40", "/bin/sh", "-c", "exec cat")
			restarted, _ := w.paneCallerOn(server)
			bind(restarted, "alice", restarted.env["TMUX_PANE"])
			requireJSONEqual(t, "rebound identity", restarted.jsonCommand("x", "show", id)["identity"], alice)
			requireMalformed()
		})
	})

	// Ported: recovers a timed-out explicit exchange and shows the exact
	// virtualized final body without reading the terminal.
	t.Run("timed-out virtualized final", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, _ := w.agentWorld(map[string]string{"MOCK_GATE": "1", "MOCK_MODE": "virtualized"})
			w.createdPublicIdentity("VirtualizedOwner")
			w.calibrateTripwire()
			const token = "exchange-virtualized-final-🙂-日本語"
			lines := []string{"VIRTUALIZED-BEGIN:" + token}
			for index := 1; index <= 200; index++ {
				lines = append(lines, "VIRTUALIZED-LINE-"+leftPad(index)+":"+token)
			}
			expected := strings.Join(append(lines, "VIRTUALIZED-END:"+token), "\n")
			timedOut := caller.run("talk", self.pane, token, "--identity", "virtualizedowner", "--no-preamble", "--timeout", "1", "--json")
			doc := w.documentOf(timedOut, nil)
			id, _ := doc["requestId"].(string)
			if timedOut.ExitCode != 4 || doc["status"] != "timeout" || field(doc, "error.code") != "TIMEOUT" || !requestIDShape.MatchString(id) {
				t.Fatalf("talk exit %d %v", timedOut.ExitCode, doc)
			}
			if self.has("submitted", id) {
				t.Fatal("reply submitted before the gate opened")
			}
			self.release(id + ".release")
			self.waitEvent("submitted", id)
			if self.file(id+".body") != expected {
				t.Fatal("submitted body differs")
			}
			var item map[string]any
			for _, raw := range w.jsonCommand("x", "list", "--identity", "virtualizedowner")["items"].([]any) {
				if candidate := raw.(map[string]any); candidate["requestId"] == id {
					item = candidate
				}
			}
			revision, _ := item["revision"].(float64)
			requireSubset(t, item, map[string]any{"acknowledged": false, "final.status": "retained", "final.bodyBytes": float64(len(expected))})
			if revision <= 1 {
				t.Fatalf("item %v", item)
			}
			requireSubset(t, w.jsonCommand("x", "ack", id, "--identity", "virtualizedowner", "--revision", strconv.Itoa(int(revision))),
				map[string]any{"changed": true, "revision": revision})
			exchange := w.jsonCommand("x", "show", id, "--identity", "virtualizedowner")["exchange"].(map[string]any)
			final := exchange["final"].(map[string]any)
			requireNumbers(t, "final", final, "submittedAtMs", "expiresAtMs")
			requireJSONEqual(t, "final", final, map[string]any{"status": "retained", "response": expected, "bodyBytes": float64(len(expected)),
				"submittedAtMs": final["submittedAtMs"], "expiresAtMs": final["expiresAtMs"]})
			if exchange["acknowledged"] != true || exchange["settled"] != true {
				t.Fatalf("exchange %v", exchange)
			}
			w.requireNoTmux()
			if strings.Contains(self.server.Run("capture-pane", "-p", "-t", self.pane), "VIRTUALIZED-LINE-100:"+token) {
				t.Fatal("the terminal shows the full body")
			}
		})
	})

	// Ported: queues, listens, inspects, replies and retrieves an inbox
	// request without tmux or Office.
	t.Run("inbox without tmux or Office", func(t *testing.T) {
		t.Parallel()
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			sender, receiver := w.createdPublicIdentity("Inbox Sender"), w.createdPublicIdentity("Inbox Receiver")
			w.calibrateTripwire()
			queued := w.jsonCommand("talk", "inbox receiver", "docker inbox review", "--identity", "inbox sender", "--detach")
			id, _ := queued["requestId"].(string)
			if _, has := queued["pane"]; has || queued["status"] != "queued" || queued["recipientIdentityId"] != receiver["id"] {
				t.Fatalf("queued %v", queued)
			}
			incoming := w.listenOnce("inbox receiver")
			requireSubset(t, incoming, map[string]any{"reason": "messages", "identityId": receiver["id"]})
			items := incoming["items"].([]any)
			if len(items) != 1 {
				t.Fatalf("incoming %v", incoming)
			}
			requireSubset(t, items[0].(map[string]any), map[string]any{"requestId": id, "revision": float64(1), "kind": "request",
				"delivery": "queued", "inspectCommand": w.binary + " x show " + id + " --incoming --identity 'inbox receiver'"})
			if encoded, _ := json.Marshal(incoming); strings.Contains(string(encoded), "docker inbox review") || strings.Contains(string(encoded), "receipt") {
				t.Fatalf("listen leaks: %s", encoded)
			}
			detail := w.jsonCommand("x", "show", id, "--incoming", "--identity", "inbox receiver")
			receipt, _ := field(detail, "exchange.reply.receipt").(string)
			if field(detail, "exchange.prompt.message") != "docker inbox review" || !strings.HasPrefix(receipt, "v2_") {
				t.Fatalf("detail %v", detail)
			}
			w.jsonCommand("reply", id, "--receipt", receipt, "--message", "docker review complete")
			requireSubset(t, w.jsonCommand("result", id), map[string]any{"status": "completed", "response": "docker review complete"})
			notice := w.listenOnce("inbox sender")
			requireSubset(t, notice, map[string]any{"reason": "messages", "identityId": sender["id"]})
			if items := notice["items"].([]any); len(items) != 1 {
				t.Fatalf("notice %v", notice)
			} else {
				requireSubset(t, items[0].(map[string]any), map[string]any{"requestId": id, "kind": "response", "revision": float64(2)})
			}
			if encoded, _ := json.Marshal(notice); strings.Contains(string(encoded), "docker review complete") {
				t.Fatalf("notice leaks: %s", encoded)
			}
			w.requireNoTmux()
			requireMissing(t, filepath.Join(w.root, "office", "service.json"))
		})
	})

	// Ported: delivers the exact queued request to a running listener and
	// cleans up.
	t.Run("running listener", func(t *testing.T) {
		t.Parallel()
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.createdPublicIdentity("Wake Sender")
			receiver := w.createdPublicIdentity("Wake Receiver")
			listener := w.startCLI("--json", "x", "listen", "--identity", "wake receiver", "--timeout", "5s", "--debounce", "1ms")
			w.waitListening(listener)
			id, _ := w.jsonCommand("talk", "wake receiver", "wake this exact listener", "--identity", "wake sender", "--detach")["requestId"].(string)
			code, doc := listener.wait()
			items, _ := doc["items"].([]any)
			if code != 0 || len(doc) != 4 || doc["reason"] != "messages" || doc["identityId"] != receiver["id"] || doc["nextAfter"] != nil || len(items) != 1 {
				t.Fatalf("listener exit %d %v", code, doc)
			}
			requireSubset(t, items[0].(map[string]any), map[string]any{"requestId": id, "revision": float64(1), "kind": "request"})
		})
	})

	// Ported: keeps a published inbox request replyable after its sender
	// interrupts the wait.
	t.Run("sender interrupts the wait", func(t *testing.T) {
		t.Parallel()
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.calibrateTripwire()
			sender, receiver := w.createdPublicIdentity("Waiting Sender"), w.createdPublicIdentity("Offline Receiver")
			const message = "Review the frozen whiteboard snapshot.\nDo not cancel when I stop waiting."
			waiting := w.startCLI("--json", "talk", "offline receiver", message, "--identity", "waiting sender", "--timeout", "120")
			attempts := func() []map[string]any { return w.rows("SELECT * FROM request_attempts") }
			waitForPrivateFake(t, t.Context(), func() (bool, error) {
				rows := attempts()
				return len(rows) == 1 && rows[0]["status"] == "queued" && rows[0]["wait_active"] == int64(1), nil
			})
			before := attempts()[0]
			id, _ := before["request_id"].(string)
			requireSubset(t, before, map[string]any{"message_text": message, "originator_identity_id": sender["id"], "recipient_identity_id": receiver["id"]})
			waiting.interrupt()
			code, doc := waiting.wait()
			if code != 1 || doc["requestId"] != id || field(doc, "error.code") != "INTERRUPTED" {
				t.Fatalf("interrupted exit %d %v", code, doc)
			}
			after := attempts()
			if len(after) != 1 {
				t.Fatalf("attempts %v", after)
			}
			if _, ok := after[0]["wait_released_at_ms"].(int64); !ok {
				t.Fatalf("wait not released: %v", after[0])
			}
			want := map[string]any{}
			for key, value := range before {
				want[key] = value
			}
			want["wait_active"], want["wait_released_at_ms"] = int64(0), after[0]["wait_released_at_ms"]
			requireJSONEqual(t, "attempt after interrupt", after[0], want)
			items := w.listenOnce("offline receiver")["items"].([]any)
			if len(items) != 1 {
				t.Fatalf("incoming %v", items)
			}
			requireSubset(t, items[0].(map[string]any), map[string]any{"requestId": id, "acknowledged": false})
			detail := w.jsonCommand("x", "show", id, "--incoming", "--identity", "offline receiver")
			if field(detail, "exchange.prompt.message") != message {
				t.Fatalf("detail %v", detail)
			}
			w.jsonCommand("reply", id, "--receipt", field(detail, "exchange.reply.receipt").(string), "--message", "Reviewed after you left.")
			requireSubset(t, w.jsonCommand("result", id), map[string]any{"status": "completed", "response": "Reviewed after you left."})
			w.requireNoTmux()
		})
	})

	// Ported: interrupts a listener without acknowledging or mutating its
	// queued request.
	t.Run("interrupted listener", func(t *testing.T) {
		t.Parallel()
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.createdPublicIdentity("Interrupt Sender")
			w.createdPublicIdentity("Interrupt Receiver")
			id, _ := w.jsonCommand("talk", "interrupt receiver", "remain unread after interrupt", "--identity", "interrupt sender", "--detach")["requestId"].(string)
			attempt := func() map[string]any {
				return attemptOf(t, w.rows("SELECT * FROM request_attempts"), id)
			}
			before := attempt()
			requireSubset(t, before, map[string]any{"status": "queued", "wait_active": int64(0)})
			listener := w.startCLI("--json", "x", "listen", "--identity", "interrupt receiver", "--timeout", "120s", "--debounce", "120s")
			w.waitListening(listener)
			listener.interrupt()
			code, doc := listener.wait()
			if code != 1 || field(doc, "error.code") != "INTERRUPTED" {
				t.Fatalf("listener exit %d %v", code, doc)
			}
			requireJSONEqual(t, "attempt", attempt(), before)
			items := w.listenOnce("interrupt receiver")["items"].([]any)
			if len(items) != 1 {
				t.Fatalf("remaining %v", items)
			}
			requireSubset(t, items[0].(map[string]any), map[string]any{"requestId": id, "acknowledged": false})
		})
	})
}

func leftPad(n int) string {
	s := strconv.Itoa(n)
	return strings.Repeat("0", 3-len(s)) + s
}
