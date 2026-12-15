package cli

import (
	"database/sql"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// badgeOption is the arm's tmux badge option, as agentOption.
func (w *cliProcessWorld) badgeOption() string {
	if w.binary == "tmt" {
		return "@tmt.badge"
	}
	return tmux.BadgeOption
}

// Ported: identity rename (identity-rename.e2e).
func TestIdentityRenameProcess(t *testing.T) {
	t.Parallel()
	// Ported: keeps the UUID, binding, pending work and remembered session
	// while the pane shows the new name.
	t.Run("live rename keeps everything keyed by the UUID", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			const session = "7c41e9d2-77aa-4c3d-9f10-3b2a1c0d9e8f"
			caller, self, base := w.agentWorld(nil)
			server := self.server
			caller.jsonCommand("config", "set", "ui.paneBadge", "on", "--global")
			agent := w.mockAgent(base, server, map[string]string{"MOCK_GATE": "1"})
			badge := func() string {
				return strings.TrimSpace(server.Run("-u", "show-options", "-p", "-qv", "-t", agent.pane, w.badgeOption()))
			}
			id := caller.jsonCommand("add", agent.pane, "opus-tmt-peer-2", "-s")["id"].(string)
			db, err := sql.Open("sqlite", w.database)
			if err != nil {
				t.Fatal(err)
			}
			_, err = db.ExecContext(w.ctx, `INSERT OR REPLACE INTO identity_session_preferences
				(identity_id, preferred_harness, remembered_harness, runtime_mode, provider_session_id)
				VALUES (?, 'claude', 'claude', 'default', ?)`, id, session)
			if err := errorsJoin(err, db.Close()); err != nil {
				t.Fatal(err)
			}
			caller.jsonCommand("room", "create", "crew")
			caller.jsonCommand("room", "join", "crew", "--identity", "opus-tmt-peer-2")
			caller.jsonCommand("identity", "meta", "set", "team", "core", "--identity", "opus-tmt-peer-2")
			if got := badge(); got != "opus-tmt-peer-2 (tmt)" {
				t.Fatalf("badge %q", got)
			}
			// A request the old name addressed, answered only after the rename.
			pending := caller.jsonCommand("talk", "opus-tmt-peer-2", "before the rename", "--no-preamble", "--detach")["requestId"].(string)
			agent.waitEvent("request", pending)

			// Concurrent reads while the name changes never detach the binding.
			type outcome struct {
				result ports.Bounded
				err    error
			}
			done := make(chan outcome, 4)
			commands := [][]string{{"rename", "opus-tmt-peer-2", "tmt-peer-2", "--json"}, {"ls", "--json"}, {"ls", "--json"}, {"ls", "--json"}}
			for _, args := range commands {
				go func() {
					result, err := caller.start(w.sandbox, nil, nil, args...)
					done <- outcome{result, err}
				}()
			}
			var renamed map[string]any
			for range commands {
				got := <-done
				doc := w.documentOf(got.result, got.err)
				if got.result.ExitCode != 0 {
					t.Fatalf("concurrent command %+v %v", got.result, doc)
				}
				if _, ok := doc["renamed"]; ok {
					renamed = doc
					continue
				}
				for _, item := range doc["identities"].([]any) {
					if row := item.(map[string]any); row["id"] == id && row["presence"] != "active" {
						t.Fatalf("listing during rename %v", row)
					}
				}
			}
			requireSubset(t, renamed, map[string]any{"renamed": true, "previousName": "opus-tmt-peer-2", "identity.id": id,
				"identity.name": "tmt-peer-2", "identity.canonicalName": "tmt-peer-2", "identity.lifetime": "saved",
				"pane": map[string]any{"id": agent.pane, "updated": true}})
			if got := badge(); got != "tmt-peer-2 (tmt)" {
				t.Fatalf("badge %q", got)
			}
			marker := jsonValue(t, []byte(w.paneMarker(server, agent.pane))).(map[string]any)
			requireSubset(t, marker, map[string]any{"globalIdentity.name": "tmt-peer-2", "globalIdentity.identityId": id})

			// The old name is gone; everything keyed by the UUID answers to the new one.
			if message := caller.preflightError(3, "NAME_NOT_FOUND", "talk", "opus-tmt-peer-2", "hello", "--detach"); message != "Identity 'opus-tmt-peer-2' was not found." {
				t.Fatalf("old name %q", message)
			}
			shown := w.jsonCommand("identity", "show", "tmt-peer-2")
			if field(shown, "identity.id") != id || field(shown, "resume.session") != session {
				t.Fatalf("show %v", shown)
			}
			if got := caller.jsonCommand("identity", "meta", "get", "team", "--identity", "tmt-peer-2"); got["value"] != "core" {
				t.Fatalf("meta %v", got)
			}
			if got := field(caller.jsonCommand("room", "show", "crew"), "room.memberIds"); !reflect.DeepEqual(got, []any{id}) {
				t.Fatalf("room members %v", got)
			}
			agent.release(pending + ".release")
			agent.waitEvent("submitted", pending)
			requireSubset(t, caller.jsonCommand("result", pending), map[string]any{"status": "completed",
				"response": "mock-agent response: before the rename"})
			agent.release("release")
			reply := caller.jsonCommand("talk", "tmt-peer-2", "after the rename", "--no-preamble", "--timeout", "8")
			if !strings.Contains(reply["response"].(string), "mock-agent response: after the rename") {
				t.Fatalf("after rename %v", reply)
			}
		})
	})

	// Ported: refuses a name another identity holds and renames the display
	// case in place.
	t.Run("taken name refused, display case renamed", func(t *testing.T) {
		t.Parallel()
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			ada := w.jsonCommand("identity", "create", "Ada")["identity"].(map[string]any)
			w.jsonCommand("identity", "create", "Bob")
			taken := w.run("rename", "Ada", "bob", "--json")
			requireJSONEqual(t, "taken", w.documentOf(taken, nil), map[string]any{"error": map[string]any{
				"code": "NAME_ALREADY_ACTIVE", "message": "Another identity is already named 'bob'."}})
			if taken.ExitCode != 5 {
				t.Fatalf("taken exit %d", taken.ExitCode)
			}
			w.requireText("✓ Renamed Ada to ADA\n", "identity", "rename", "ada", "ADA")
			requireSubset(t, w.jsonCommand("identity", "show", "ada"), map[string]any{"identity.id": ada["id"],
				"identity.name": "ADA", "identity.canonicalName": "ada"})
		})
	})
}
