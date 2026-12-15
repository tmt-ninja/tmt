package cli

import (
	"regexp"
	"strings"
	"testing"
)

var identityIDShape = regexp.MustCompile(`^[0-9a-f-]{36}$`)

func (w *cliProcessWorld) roomAttempts() []map[string]any {
	w.t.Helper()
	return w.rows(`SELECT request_id, originator_kind, originator_identity_id, room_id, status, route_kind, wake_state,
		message_text FROM request_attempts ORDER BY request_id`)
}

// Ported: shared rooms across real tmux and inbox delivery (rooms.e2e).
func TestRoomsProcess(t *testing.T) {
	t.Parallel()
	// Ported: preserves verified caller provenance and unknown outside-owner
	// provenance.
	t.Run("caller provenance", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, agent, _ := w.agentWorld(nil)
			named := caller.jsonCommand("name", "Caller", "-s")
			callerID, _ := named["id"].(string)
			if !identityIDShape.MatchString(callerID) || named["bound"] != true {
				t.Fatalf("name %v", named)
			}
			caller.jsonCommand("identity", "create", "Receiver")
			room := field(caller.jsonCommand("room", "create", "Design"), "room.id").(string)
			caller.jsonCommand("room", "join", room, "--identity", "Receiver")
			verified := onlyItem(t, caller.jsonCommand("room", "send", room, "From a bound caller"))
			owner := onlyItem(t, caller.outside().jsonCommand("room", "send", room, "From an outside owner"))
			for _, item := range []map[string]any{verified, owner} {
				if item["acceptance"] != "queued" {
					t.Fatalf("receipt %v", item)
				}
			}
			attempts := w.roomAttempts()
			if len(attempts) != 2 {
				t.Fatalf("attempts %v", attempts)
			}
			requireSubset(t, attemptOf(t, attempts, verified["requestId"].(string)), map[string]any{"originator_kind": "verified",
				"originator_identity_id": callerID, "room_id": room, "status": "queued", "message_text": "From a bound caller"})
			requireSubset(t, attemptOf(t, attempts, owner["requestId"].(string)), map[string]any{"originator_kind": "unknown",
				"originator_identity_id": nil, "room_id": room, "status": "queued", "message_text": "From an outside owner"})
			if agent.has("request", "") {
				t.Fatalf("pane received %q", agent.events())
			}
		})
	})

	// Ported: sends a room-scoped pane request to one member and rejects
	// another bound pane.
	t.Run("room-scoped pane request", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, base := w.agentWorld(nil)
			member := w.mockAgent(base, self.server, nil)
			outsider := w.mockAgent(base, self.server, nil)
			caller.jsonCommand("name", "Caller", "-s")
			caller.jsonCommand("add", member.pane, "Member")
			caller.jsonCommand("add", outsider.pane, "Outside")
			room := field(caller.jsonCommand("room", "create", "Design"), "room.id").(string)
			caller.jsonCommand("room", "join", room, "--identity", "Member")
			options := []string{"--room", room, "--no-preamble", "--timeout", "8"}
			completed := caller.jsonCommand(append([]string{"talk", "Member", "Review the room drawing"}, options...)...)
			id, _ := completed["requestId"].(string)
			if completed["status"] != "completed" || completed["response"] != "mock-agent response: Review the room drawing" {
				t.Fatalf("talk %v", completed)
			}
			member.waitEvent("submitted", id)
			attempts := w.roomAttempts()
			if len(attempts) != 1 {
				t.Fatalf("attempts %v", attempts)
			}
			requireSubset(t, attempts[0], map[string]any{"request_id": id, "room_id": room, "status": "queued", "route_kind": "inbox", "wake_state": "sent"})
			caller.preflightError(1, "ROOM_RECIPIENT_NOT_MEMBER", append([]string{"talk", "Outside", "Must not be delivered"}, options...)...)
			if n := len(w.roomAttempts()); n != 1 {
				t.Fatalf("attempts %d", n)
			}
			for _, a := range []*mockAgent{self, outsider} {
				if a.has("request", "") {
					t.Fatalf("non-member received %q", a.events())
				}
			}
			if got := strings.Count(member.file("events"), "request "); got != 1 {
				t.Fatalf("member requests %d", got)
			}
		})
	})
}
