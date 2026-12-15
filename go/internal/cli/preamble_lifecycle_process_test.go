package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func (w *cliProcessWorld) canonicalID(name string) string {
	w.t.Helper()
	quoted := strings.ReplaceAll(strings.ToLower(name), "'", "''")
	rows := w.rows("SELECT id FROM identities WHERE canonical_name = '" + quoted + "'")
	if len(rows) != 1 {
		w.t.Fatalf("identity %s: %v", name, rows)
	}
	return rows[0]["id"].(string)
}

func (w *cliProcessWorld) preambleCounters() map[string]any {
	w.t.Helper()
	counters := map[string]any{}
	for _, row := range w.rows("SELECT identity_id, reserved_count FROM preamble_counters") {
		counters[row["identity_id"].(string)] = row["reserved_count"]
	}
	return counters
}

func paneTitle(server *tmuxtest.Server, pane string) string {
	return server.Run("display-message", "-p", "-t", pane, "#{pane_title}")
}

func paneTarget(server *tmuxtest.Server, pane string) string {
	return strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{session_name}:#{window_index}.#{pane_index}"))
}

// in runs one JSON command from dir and returns its exit code and document.
func (w *cliProcessWorld) in(dir string, args ...string) (int, map[string]any) {
	w.t.Helper()
	result, err := w.start(dir, nil, nil, append(args, "--json")...)
	if err != nil || len(result.Stderr) != 0 {
		w.t.Fatalf("%q: %+v stderr %q (%v)", args, result, result.Stderr, err)
	}
	return result.ExitCode, w.documentOf(result, nil)
}

// causalTalk is the e2e causalTalk: a completed talk whose request reached
// agent with exactly the expected payload, preamble first when given.
func (w *cliProcessWorld) causalTalk(agent *mockAgent, target, message, preamble string, extra ...string) {
	w.t.Helper()
	out := w.jsonCommand(append([]string{"talk", target, message, "--timeout", "8"}, extra...)...)
	id, _ := out["requestId"].(string)
	if out["status"] != "completed" || !strings.Contains(out["response"].(string), message) || !requestIDShape.MatchString(id) {
		w.t.Fatalf("talk %v", out)
	}
	want := message
	if preamble != "" {
		// The mock joins non-empty lines: the transport's blank separator is
		// not part of the recorded payload.
		want = "[SYSTEM: " + preamble + "]\n" + message
	}
	agent.waitEvent("submitted", id)
	if got := agent.file(id + ".message"); got != want {
		w.t.Fatalf("delivered %q, want %q", got, want)
	}
}

// Ported: durable identity preambles (preamble-lifecycle.e2e).
func TestPreambleLifecycleProcess(t *testing.T) {
	t.Parallel()
	// Ported: stores by durable identity, stays offline, and survives legacy
	// files and rebinding.
	t.Run("durable storage across legacy files and rebinding", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, base := w.agentWorld(nil)
			server, pane := self.server, self.pane
			caller.jsonCommand("name", "Durable", "-s")
			const roleText = "Role remains separate from the preamble."
			caller.jsonCommand("role", "set", roleText)
			legacy := filepath.Join(w.sandbox, "tmux-team.json")
			const legacyBytes = "{\n  \"Durable\": {\"pane\": \"%999\", \"preamble\": \"legacy\"},\n  \"LegacyOnly\": {\"pane\": \"%998\", \"preamble\": \"old\"}\n}\n"
			writeFixture(t, legacy, legacyBytes)
			unrelated := filepath.Join(w.sandbox, "unrelated")
			if err := os.Mkdir(unrelated, 0o700); err != nil {
				t.Fatal(err)
			}
			malformed := filepath.Join(unrelated, "tmux-team.json")
			const malformedBytes = "{ this is intentionally malformed legacy data\n"
			writeFixture(t, malformed, malformedBytes)
			metadata, title := w.paneMarker(server, pane), paneTitle(server, pane)
			durableID := w.canonicalID("Durable")
			const content = "Use the SQLite profile.\n日本語 survives rebinding."
			ok := func(label string, code int, doc map[string]any, want map[string]any) {
				t.Helper()
				if code != 0 {
					t.Fatalf("%s exit %d %v", label, code, doc)
				}
				requireJSONEqual(t, label, doc, want)
			}
			fail := func(label string, code int, doc map[string]any, wantCode int, errorCode string) {
				t.Helper()
				if code != wantCode || field(doc, "error.code") != errorCode {
					t.Fatalf("%s exit %d %v, want %d %s", label, code, doc, wantCode, errorCode)
				}
			}
			files := func() {
				t.Helper()
				if string(mustRead(t, legacy)) != legacyBytes || string(mustRead(t, malformed)) != malformedBytes {
					t.Fatal("legacy files changed")
				}
			}
			code, doc := w.in(unrelated, "preamble", "set", "Durable", content)
			ok("set", code, doc, map[string]any{"agent": "Durable", "preamble": content, "status": "set"})
			code, doc = w.in(unrelated, "preamble", "show", "durable")
			ok("show", code, doc, map[string]any{"agent": "Durable", "preamble": content})
			code, doc = w.in(unrelated, "preamble", "show")
			ok("list", code, doc, map[string]any{"preambles": []any{map[string]any{"agent": "Durable", "preamble": content}}})
			files()
			if w.paneMarker(server, pane) != metadata || paneTitle(server, pane) != title {
				t.Fatal("offline preamble changed the pane")
			}
			w.requireNoTmux()
			if code, doc := w.in(unrelated, "role", "show", "--identity", "Durable"); code != 0 || field(doc, "role.content") != roleText {
				t.Fatalf("role %d %v", code, doc)
			}
			for _, op := range []string{"show", "clear"} {
				code, doc := w.in(unrelated, "preamble", op, "LegacyOnly")
				fail(op+" LegacyOnly", code, doc, 3, "NAME_NOT_FOUND")
			}
			code, doc = w.in(unrelated, "preamble", "set", "LegacyOnly", "must not create an identity")
			fail("set LegacyOnly", code, doc, 3, "NAME_NOT_FOUND")
			code, doc = w.in(unrelated, "preamble", "set", "Durable", strings.Repeat("x", 65_537))
			fail("too large", code, doc, 1, "PREAMBLE_INPUT_TOO_LARGE")
			code, doc = w.in(unrelated, "preamble", "set", "Durable", " \t\n ")
			fail("blank", code, doc, 1, "PREAMBLE_INPUT_INVALID")
			shown := map[string]any{"agent": "Durable", "preamble": content}
			requireJSONEqual(t, "show after refusals", w.jsonCommand("preamble", "show", "Durable"), shown)
			files()
			if w.paneMarker(server, pane) != metadata || paneTitle(server, pane) != title {
				t.Fatal("refusals changed the pane")
			}
			caller.jsonCommand("unbind")
			requireJSONEqual(t, "show after unbind", w.jsonCommand("preamble", "show", "Durable"), shown)
			replacement := w.mockAgent(base, server, nil)
			caller.jsonCommand("add", replacement.pane, "durable")
			server.Run("kill-pane", "-t", replacement.pane)
			requireJSONEqual(t, "show after pane death", w.jsonCommand("preamble", "show", "DURABLE"), shown)
			// Restart: a fresh server and agent pane take the old one's place.
			server.Run("kill-server")
			again, fresh, _ := w.agentWorld(nil)
			again.jsonCommand("add", fresh.pane, "Durable")
			if w.canonicalID("durable") != durableID {
				t.Fatal("rebind created a new identity")
			}
			reboundMetadata, reboundTitle := w.paneMarker(fresh.server, fresh.pane), paneTitle(fresh.server, fresh.pane)
			requireJSONEqual(t, "show after restart", w.jsonCommand("preamble", "show", "Durable"), shown)
			if got := field(w.jsonCommand("role", "show", "--identity", "Durable"), "role.content"); got != roleText {
				t.Fatalf("role after restart %v", got)
			}
			requireJSONEqual(t, "clear", w.jsonCommand("preamble", "clear", "Durable"), map[string]any{"agent": "Durable", "status": "cleared"})
			requireJSONEqual(t, "clear again", w.jsonCommand("preamble", "clear", "Durable"), map[string]any{"agent": "Durable", "status": "not_set"})
			if w.paneMarker(fresh.server, fresh.pane) != reboundMetadata || paneTitle(fresh.server, fresh.pane) != reboundTitle {
				t.Fatal("clear changed the pane")
			}
			if string(mustRead(t, legacy)) != legacyBytes {
				t.Fatal("legacy file changed")
			}
			if got := field(w.jsonCommand("role", "show", "--identity", "Durable"), "role.content"); got != roleText {
				t.Fatalf("role after clear %v", got)
			}
			w.requireNoTmux()
		})
	})

	// Ported: injects causal identity preambles for named and bound targets
	// without advancing skipped counters.
	t.Run("causal injection and counters", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, base := w.agentWorld(nil)
			server := self.server
			peer := w.mockAgent(base, server, nil)
			caller.jsonCommand("add", peer.pane, "Peer")
			const preamble = "Peer-specific system context"
			requireJSONEqual(t, "set", w.jsonCommand("preamble", "set", "Peer", preamble), map[string]any{"agent": "Peer", "preamble": preamble, "status": "set"})
			global := func(key, value string) { w.jsonCommand("config", "set", key, value, "--global") }
			global("preambleEvery", "2")
			peerID := w.canonicalID("Peer")
			// Legacy counters were keyed by display name; they must not affect this identity.
			state := filepath.Join(w.root, "state.json")
			const stateBytes = `{"requests":{},"preambleCounters":{"Peer":99}}` + "\n"
			writeFixture(t, state, stateBytes)
			counters := func(want map[string]any) {
				t.Helper()
				if got := w.preambleCounters(); !reflect.DeepEqual(got, want) {
					t.Fatalf("counters %v, want %v", got, want)
				}
			}
			caller.jsonCommand("config", "set", "preambleEvery", "0")
			before := w.preambleCounters()
			caller.causalTalk(peer, "Peer", "local zero overrides global frequency", "")
			counters(before)
			caller.jsonCommand("config", "clear", "preambleEvery")
			caller.causalTalk(peer, "Peer", "first", preamble)
			counters(map[string]any{peerID: int64(1)})
			caller.causalTalk(peer, "Peer", "explicitly raw", "", "--no-preamble")
			counters(map[string]any{peerID: int64(1)})
			legacyPane := w.mockAgent(base, server, nil)
			marker, err := json.Marshal(map[string]any{"version": 1, "globalIdentity": map[string]any{"name": "Peer", "canonicalName": "peer"},
				"workspaces": map[string]any{w.sandbox: map[string]any{"name": "Peer", "preamble": "legacy workspace preamble"}}})
			if err != nil {
				t.Fatal(err)
			}
			server.Run("set-option", "-p", "-t", legacyPane.pane, w.agentOption(), string(marker))
			legacyMarker := w.paneMarker(server, legacyPane.pane)
			legacy := filepath.Join(w.sandbox, "tmux-team.json")
			const legacyBytes = "{\n  \"Peer\": {\"pane\": \"%998\", \"preamble\": \"legacy\"}\n}\n"
			writeFixture(t, legacy, legacyBytes)
			target := paneTarget(server, peer.pane)
			caller.causalTalk(peer, target, "direct second", "")
			counters(map[string]any{peerID: int64(2)})
			caller.causalTalk(peer, "Peer", "third ordinary", preamble)
			counters(map[string]any{peerID: int64(3)})
			if w.paneMarker(server, legacyPane.pane) != legacyMarker || string(mustRead(t, legacy)) != legacyBytes || legacyPane.has("request", "") {
				t.Fatal("legacy marker pane or file changed")
			}
			global("preambleEvery", "0")
			caller.causalTalk(peer, "Peer", "zero disables", "")
			counters(map[string]any{peerID: int64(3)})
			global("preambleEvery", "2")
			caller.causalTalk(peer, "Peer", "zero did not advance", "")
			counters(map[string]any{peerID: int64(4)})
			global("preambleMode", "disabled")
			caller.causalTalk(peer, "Peer", "disabled does not advance", "")
			counters(map[string]any{peerID: int64(4)})
			global("preambleMode", "always")
			// Counter 4 would be skipped; this fifth attempt proves disabled
			// mode did not advance it.
			caller.causalTalk(peer, target, "direct bound", preamble)
			counters(map[string]any{peerID: int64(5)})
			unnamed := w.mockAgent(base, server, nil)
			caller.causalTalk(unnamed, paneTarget(server, unnamed.pane), "direct unnamed", "")
			counters(map[string]any{peerID: int64(5)})
			if string(mustRead(t, state)) != stateBytes || string(mustRead(t, legacy)) != legacyBytes {
				t.Fatal("legacy state changed")
			}
			w.requireNoTmux()
		})
	})
}
