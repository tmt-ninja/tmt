package cli

import (
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func (w *cliProcessWorld) allAttempts() []map[string]any {
	w.t.Helper()
	return w.rows("SELECT * FROM request_attempts ORDER BY request_id")
}

// pinnedOutside is caller without its tmux context, with tmux pinned to the
// private server's socket as the e2e outside-tmux wrapper does, so an
// explicit pane resolves there.
func pinnedOutside(t *testing.T, caller *cliProcessWorld, server *tmuxtest.Server) *cliProcessWorld {
	t.Helper()
	pinned, _ := traceTmux(t, caller.outside())
	pinned.env["TMT_TEST_SOCKET"] = server.Socket
	return pinned
}

// requireFrame checks the reply frame's opening line for id.
func (m *mockAgent) requireFrame(id, from string) {
	m.t.Helper()
	if got := m.file(id + ".frame"); got != `<tmt-reply from="`+from+`">` {
		m.t.Fatalf("frame %q, want from %q", got, from)
	}
}

// Ported: TMT-55 request context and provenance (request-context.e2e).
func TestRequestContextProcess(t *testing.T) {
	t.Parallel()
	// Ported: escapes sender markup without changing stored attribution or
	// exact replies.
	t.Run("escaped sender markup", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, base := w.agentWorld(nil)
			peer := w.mockAgent(base, self.server, nil)
			const sender = `A&"<'>&amp;`
			caller.jsonCommand("identity", "create", sender)
			senderID := w.canonicalID(sender)
			const original = "Review the sender label."
			completed := pinnedOutside(t, caller, self.server).jsonCommand("talk", peer.pane, original, "--identity", "a&\"<'>&amp;", "--no-preamble", "--timeout", "8")
			id := completed["requestId"].(string)
			peer.waitEvent("request", id)
			peer.requireFrame(id, "A&amp;&quot;&lt;&apos;&gt;&amp;amp;")
			if peer.file(id+".message") != original || completed["status"] != "completed" || completed["response"] != "mock-agent response: "+original {
				t.Fatalf("talk %v, delivered %q", completed, peer.file(id+".message"))
			}
			requireSubset(t, attemptOf(t, w.allAttempts(), id), map[string]any{"originator_kind": "explicit",
				"originator_identity_id": senderID, "message_text": original, "wait_active": int64(0)})
		})
	})

	// Ported: retains original bound context while delivery composes
	// preamble and receipt framing.
	t.Run("bound context and composed delivery", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, base := w.agentWorld(nil)
			peer := w.mockAgent(base, self.server, map[string]string{"MOCK_GATE": "1"})
			caller.jsonCommand("name", "Caller", "-s")
			caller.jsonCommand("add", peer.pane, "Peer")
			callerID, peerID := w.canonicalID("Caller"), w.canonicalID("Peer")
			caller.jsonCommand("preamble", "set", "Peer", "Review before answering.")
			const original, protected = "if (!ready) { return; }", "if (！ready) { return; }"
			const delivered = "[SYSTEM: Review before answering.]\n" + protected
			run := caller.startCLI("--json", "talk", "Peer", original, "--timeout", "8")
			id := peer.requestFor(delivered)
			peer.requireFrame(id, "Caller")
			prepared := w.waitAttempts(func(rows []map[string]any) bool { return len(rows) == 1 && rows[0]["wake_state"] == "sent" })
			row := w.allAttempts()[0]
			requireSubset(t, row, map[string]any{"request_id": id, "originator_kind": "verified", "originator_identity_id": callerID,
				"recipient_identity_id": peerID, "message_text": original, "message_bytes": int64(len(original)), "inject_preamble": int64(1),
				"wait_active": int64(1), "status": "queued", "route_kind": "inbox", "wake_state": "sent"})
			if row["message_expires_at_ms"] != row["prepared_at_ms"].(int64)+90*86_400_000 || len(prepared) != 1 {
				t.Fatalf("retention %v", row)
			}
			if got := w.preambleCount(peerID); got != int64(1) {
				t.Fatalf("cadence %v", got)
			}
			peer.release(id + ".release")
			code, output := run.wait()
			peer.waitEvent("submitted", id)
			body := "mock-agent response: " + delivered
			if code != 0 || output["response"] != body || peer.file(id+".body") != body {
				t.Fatalf("talk exit %d %v", code, output)
			}
			keys := slices.Sorted(maps.Keys(output))
			if !reflect.DeepEqual(keys, []string{"bodyBytes", "identity", "pane", "requestId", "response", "status", "submittedAtMs", "target"}) {
				t.Fatalf("talk keys %v", keys)
			}
			requireSubset(t, output, map[string]any{"requestId": id, "target": "Peer", "pane": peer.pane, "status": "completed",
				"identity": map[string]any{"name": "Peer", "canonicalName": "peer"}})
			result := w.jsonCommand("result", id)
			if len(result) != 5 || result["requestId"] != id || result["status"] != "completed" || result["bodyBytes"] == nil || result["submittedAtMs"] == nil {
				t.Fatalf("result %v", result)
			}

			raw := caller.jsonCommand("talk", peer.pane, original, "--no-preamble", "--detach")["requestId"].(string)
			peer.waitEvent("request", raw)
			if got := peer.file(raw + ".message"); got != protected {
				t.Fatalf("raw delivered %q", got)
			}
			peer.release(raw + ".release")
			peer.waitEvent("submitted", raw)
			requireSubset(t, attemptOf(t, w.allAttempts(), raw), map[string]any{"originator_kind": "verified", "originator_identity_id": callerID,
				"recipient_identity_id": peerID, "message_text": original, "inject_preamble": int64(0), "wait_active": int64(0),
				"status": "queued", "route_kind": "inbox", "wake_state": "sent"})
			if got := w.preambleCount(peerID); got != int64(1) {
				t.Fatalf("cadence %v", got)
			}

			previous := w.allAttempts()
			caller.jsonCommand("unbind")
			caller.jsonCommand("name", "Caller", "-s")
			if w.canonicalID("Caller") != callerID {
				t.Fatal("rebind created a new caller identity")
			}
			rebound := caller.jsonCommand("talk", "Peer", "after caller rebind", "--no-preamble", "--detach")["requestId"].(string)
			peer.waitEvent("request", rebound)
			if got := peer.file(rebound + ".message"); got != "after caller rebind" {
				t.Fatalf("rebound delivered %q", got)
			}
			peer.release(rebound + ".release")
			peer.waitEvent("submitted", rebound)
			after := w.allAttempts()
			requireSubset(t, attemptOf(t, after, rebound), map[string]any{"originator_kind": "verified", "originator_identity_id": callerID,
				"recipient_identity_id": peerID, "message_text": "after caller rebind"})
			for _, row := range previous {
				requireJSONEqual(t, "earlier attempt", attemptOf(t, after, row["request_id"].(string)), row)
			}
		})
	})

	// Ported: records explicit offline, anonymous direct, and fail-closed
	// originators independently.
	t.Run("originators recorded independently", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, base := w.agentWorld(nil)
			peer := w.mockAgent(base, self.server, nil)
			anonymous := w.mockAgent(base, self.server, nil)
			caller.jsonCommand("name", "Caller", "-s")
			caller.jsonCommand("add", peer.pane, "Peer")
			callerID, peerID := w.canonicalID("Caller"), w.canonicalID("Peer")
			caller.jsonCommand("unbind")
			caller.jsonCommand("name", "BoundCaller")
			sent := func(c *cliProcessWorld, target, message string, extra ...string) string {
				t.Helper()
				id := c.jsonCommand(append([]string{"talk", target, message, "--no-preamble", "--detach"}, extra...)...)["requestId"].(string)
				return id
			}
			id := sent(caller, "Peer", "explicit overrides bound caller", "--identity", "Caller")
			peer.waitEvent("submitted", id)
			peer.requireFrame(id, "Caller")
			requireSubset(t, attemptOf(t, w.allAttempts(), id), map[string]any{"originator_kind": "explicit", "originator_identity_id": callerID,
				"recipient_identity_id": peerID, "message_text": "explicit overrides bound caller"})
			caller.jsonCommand("unbind")
			outside := caller.outside()
			explicit := sent(outside, "Peer", "explicit offline caller", "--identity", "caller")
			peer.waitEvent("submitted", explicit)
			peer.requireFrame(explicit, "Caller")
			explicitRow := attemptOf(t, w.allAttempts(), explicit)
			requireSubset(t, explicitRow, map[string]any{"originator_kind": "explicit", "originator_identity_id": callerID,
				"recipient_identity_id": peerID, "message_text": "explicit offline caller"})

			attempts, counters := len(w.allAttempts()), w.preambleCounters()
			for _, c := range []struct {
				args []string
				name string
			}{
				{[]string{"talk", "missing-recipient", "must not send", "--identity", "missing-originator"}, "missing-recipient"},
				{[]string{"talk", "Peer", "must not send", "--identity", "missing-originator"}, "missing-originator"},
			} {
				result := outside.run(append(c.args, "--json")...)
				if result.ExitCode != 3 {
					t.Fatalf("%q exit %d", c.args, result.ExitCode)
				}
				requireJSONEqual(t, c.name, w.documentOf(result, nil), map[string]any{"error": map[string]any{
					"code": "NAME_NOT_FOUND", "message": "Identity '" + c.name + "' was not found."}})
				if len(w.allAttempts()) != attempts || !reflect.DeepEqual(w.preambleCounters(), counters) || peer.inputLines("must not send") != 0 {
					t.Fatalf("%q stored or sent", c.args)
				}
			}
			unknown := sent(outside, "Peer", "anonymous caller with named recipient")
			peer.waitEvent("submitted", unknown)
			peer.requireFrame(unknown, "unknown")
			requireSubset(t, attemptOf(t, w.allAttempts(), unknown), map[string]any{"originator_kind": "unknown", "originator_identity_id": nil,
				"recipient_identity_id": peerID, "message_text": "anonymous caller with named recipient"})
			direct := sent(pinnedOutside(t, caller, self.server), anonymous.pane, "anonymous direct")
			anonymous.waitEvent("submitted", direct)
			requireSubset(t, attemptOf(t, w.allAttempts(), direct), map[string]any{"originator_kind": "unknown", "originator_identity_id": nil,
				"recipient_identity_id": nil, "message_text": "anonymous direct"})

			writeFixture(t, w.config, "{ invalid json")
			const response = "mock-agent response: explicit offline caller"
			result := w.jsonCommand("result", explicit)
			requireSubset(t, result, map[string]any{"status": "completed", "requestId": explicit, "response": response, "bodyBytes": float64(len(response))})
			if len(result) != 5 || result["submittedAtMs"] == nil {
				t.Fatalf("result %v", result)
			}
			requireJSONEqual(t, "explicit attempt", attemptOf(t, w.allAttempts(), explicit), explicitRow)
			w.requireNoTmux()
		})
	})
}
