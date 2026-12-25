package cli

import (
	"reflect"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

func (w *cliProcessWorld) liveIdentities() []map[string]any {
	w.t.Helper()
	return w.rows("SELECT id, name, canonical_name FROM identities WHERE retired_at_ms IS NULL ORDER BY canonical_name")
}

func (w *cliProcessWorld) durableRetired(canonical string) bool {
	w.t.Helper()
	rows := w.rows("SELECT retired_at_ms FROM identities WHERE canonical_name = '" + canonical + "'")
	return len(rows) == 1 && rows[0]["retired_at_ms"] != nil
}

func (w *cliProcessWorld) bindingOwners() []any {
	w.t.Helper()
	var owners []any
	for _, row := range w.rows("SELECT identity_id FROM bindings ORDER BY identity_id") {
		owners = append(owners, row["identity_id"])
	}
	return owners
}

// Ported: committed identity retention (identity-retention.e2e): keeps an
// existing offline identity through a refused binding and reuses its UUID
// on a later verified binding.
func TestIdentityRetentionProcess(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		caller, self, base := w.agentWorld(nil)
		server, pane := self.server, self.pane
		caller.jsonCommand("name", "Occupied")
		initial := w.liveIdentities()
		metadata, title := w.paneMarker(server, pane), paneTitle(server, pane)
		unchanged := func(label string) {
			t.Helper()
			if w.paneMarker(server, pane) != metadata || paneTitle(server, pane) != title {
				t.Fatalf("%s changed the pane", label)
			}
		}
		// Both preflight failures leave durable identity creation untouched.
		caller.preflightError(1, "INVALID_NAME", "name", "%123")
		caller.preflightError(3, "PANE_NOT_FOUND", "add", "%99999", "MissingPane")
		requireJSONEqual(t, "after preflight failures", w.liveIdentities(), initial)
		// A refused bind of a new name leaves no never-bound row behind.
		caller.preflightError(5, "PANE_ALREADY_BOUND", "name", "Fresh")
		requireJSONEqual(t, "after refused fresh name", w.liveIdentities(), initial)
		if !w.durableRetired("fresh") {
			t.Fatal("refused Fresh is not retired")
		}
		// run binds through the same path and is refused without launching.
		if refused := caller.run("run", "FreshRun", "/bin/sh", "-c", "exit 0"); refused.ExitCode != 5 {
			t.Fatalf("run %+v %q", refused, refused.Stderr)
		}
		requireJSONEqual(t, "after refused run", w.liveIdentities(), initial)
		if !w.durableRetired("freshrun") {
			t.Fatal("refused FreshRun is not retired")
		}
		// An identity that already exists survives the same refusal.
		caller.jsonCommand("identity", "create", "Retained")
		conflict := caller.run("name", "Retained", "--json")
		if conflict.ExitCode != 5 || len(conflict.Stderr) != 0 {
			t.Fatalf("conflict %+v %q", conflict, conflict.Stderr)
		}
		requireJSONEqual(t, "conflict", w.documentOf(conflict, nil), map[string]any{"error": map[string]any{
			"code": "PANE_ALREADY_BOUND", "message": "Pane is already bound to another name.",
			"suggestion": "Use its own name here: " + flavor.Binary + " this -- Occupied"}})
		rows := w.liveIdentities()
		if len(rows) != 2 || rows[0]["name"] != "Occupied" || rows[1]["name"] != "Retained" ||
			!identityIDShape.MatchString(rows[1]["id"].(string)) || !reflect.DeepEqual(rows[0], initial[0]) {
			t.Fatalf("identities %v", rows)
		}
		retained := rows[1]["id"].(string)
		// Inspect before reconciliation could remove a wrongly published row.
		if owners := w.bindingOwners(); !reflect.DeepEqual(owners, []any{initial[0]["id"]}) {
			t.Fatalf("binding owners %v", owners)
		}
		unchanged("refused binding")
		var presence []map[string]any
		for _, item := range caller.jsonCommand("list")["identities"].([]any) {
			row := item.(map[string]any)
			presence = append(presence, map[string]any{"name": row["name"], "presence": row["presence"]})
		}
		requireJSONEqual(t, "list", presence, []map[string]any{{"name": "Occupied", "presence": "active"}, {"name": "Retained", "presence": "offline"}})
		inactive := caller.jsonCommand("talk", "Retained", "must not be delivered", "--detach")
		if inactive["status"] != "queued" || inactive["offline"] != true || self.has("request", "") {
			t.Fatalf("offline talk %v, events %q", inactive, self.events())
		}
		const roleText, preamble = "Data-only role; never inject this text.", "Retained identity context"
		role := w.jsonCommand("role", "set", roleText, "--identity", "Retained")
		if field(role, "identity.id") != retained || field(role, "role.content") != roleText {
			t.Fatalf("role %v", role)
		}
		requireJSONEqual(t, "preamble", w.jsonCommand("preamble", "set", "Retained", preamble),
			map[string]any{"agent": "Retained", "preamble": preamble, "status": "set"})
		if repeated := caller.run("name", "RETAINED", "--json"); repeated.ExitCode != 5 {
			t.Fatalf("repeated %+v", repeated)
		}
		requireJSONEqual(t, "after repeated refusal", w.liveIdentities(), rows)
		if owners := w.bindingOwners(); !reflect.DeepEqual(owners, []any{initial[0]["id"]}) {
			t.Fatalf("binding owners %v", owners)
		}
		unchanged("repeated refusal")
		peer := w.mockAgent(base, server, nil)
		caller.jsonCommand("add", peer.pane, "retained")
		requireJSONEqual(t, "after peer bind", w.liveIdentities(), rows)
		ids := []string{rows[0]["id"].(string), rows[1]["id"].(string)}
		slices.Sort(ids)
		want := []any{ids[0], ids[1]}
		if owners := w.bindingOwners(); !reflect.DeepEqual(owners, want) {
			t.Fatalf("binding owners %v", owners)
		}
		requireJSONEqual(t, "rebound role", w.jsonCommand("role", "show", "--identity", "Retained"), role)
		w.requireNoTmux()
		const message = "retained identity can now receive"
		out := caller.jsonCommand("talk", "Retained", message, "--timeout", "8")
		id, _ := out["requestId"].(string)
		if out["status"] != "completed" || !requestIDShape.MatchString(id) {
			t.Fatalf("talk %v", out)
		}
		peer.waitEvent("submitted", id)
		// The mock joins nonblank lines, not the empty separator line.
		if got := peer.file(id + ".message"); got != "[SYSTEM: "+preamble+"]\n"+message || peer.count("request", id) != 1 || peer.count("submitted", id) != 1 {
			t.Fatalf("delivered %q, events %q", got, peer.events())
		}
		unchanged("delivery to the peer")
	})
}
