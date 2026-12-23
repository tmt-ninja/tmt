package cli

import (
	"reflect"
	"strings"
	"testing"
)

func TestVerifiedMetadataProcess(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		caller, server := w.paneCaller()
		named := caller.jsonCommand("name", "Alice")
		id := named["id"].(string)
		identity := caller.jsonCommand("identity", "show")["identity"].(map[string]any)
		if named["lifetime"] != "temporary" || identity["id"] != id || identity["name"] != "Alice" || identity["lifetime"] != "temporary" {
			t.Fatalf("temporary caller %v %v", named, identity)
		}
		set := caller.jsonCommand("identity", "meta", "set", "project", "tmt")
		get := caller.jsonCommand("identity", "meta", "get", "project")
		for _, doc := range []map[string]any{set, get} {
			if doc["identityId"] != id || doc["key"] != "project" || doc["value"] != "tmt" {
				t.Fatalf("metadata: %v", doc)
			}
		}
		list := caller.jsonCommand("identity", "meta", "list")
		if set["changed"] != true || list["identityId"] != id || list["metadata"].(map[string]any)["project"] != "tmt" {
			t.Fatalf("metadata set %v list %v", set, list)
		}
		check := func() {
			t.Helper()
			requireJSONEqual(t, "temporary owner", w.storedRows("SELECT id,lifetime FROM identities"), []map[string]any{{"id": id, "lifetime": "temporary"}})
			requireJSONEqual(t, "metadata", w.storedRows("SELECT identity_id,key,value FROM identity_metadata"), []map[string]any{{"identity_id": id, "key": "project", "value": "tmt"}})
		}
		check()
		caller.changeBindingID(server, "tampered-binding")
		caller.preflightError(1, "IDENTITY_REQUIRED", "identity", "meta", "set", "project", "other")
		if msg := caller.preflightError(1, "IDENTITY_REQUIRED", "identity", "show"); !strings.Contains(msg, "identity show <name>") {
			t.Fatalf("identity guidance: %q", msg)
		}
		check()
	})
}

func TestSavedRoleRebindProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		caller, server := w.paneCaller()
		caller.jsonCommand("name", "Alice", "-s")
		initial := caller.jsonCommand("role", "set", "saved role")
		if initial["identity"].(map[string]any)["name"] != "Alice" || initial["role"].(map[string]any)["content"] != "saved role" {
			t.Fatalf("role %v", initial)
		}
		caller.jsonCommand("preamble", "set", "Alice", "saved preamble")
		pane := caller.env["TMUX_PANE"]
		marker := caller.paneMarker(server, pane)
		caller.createIdentity("Offline")
		args := []string{"identity", "show", "Offline", "--json"}
		offline := w.run(args...)
		if offline.ExitCode != 0 || len(offline.Stderr) != 0 || !reflect.DeepEqual(offline, caller.run(args...)) {
			t.Fatalf("offline and bound identity show differ: %+v", offline)
		}
		check := func(doc map[string]any, name string) {
			t.Helper()
			identity := doc["identity"].(map[string]any)
			if identity["name"] != name || identity["lifetime"] != "saved" {
				t.Fatalf("saved %s: %v", name, identity)
			}
		}
		check(jsonValue(t, offline.Stdout).(map[string]any), "Offline")
		check(caller.jsonCommand("identity", "show"), "Alice")
		role := caller.jsonCommand("role", "set", "offline role", "--identity", "Offline")
		if role["identity"].(map[string]any)["name"] != "Offline" || caller.paneMarker(server, pane) != marker {
			t.Fatalf("offline role changed caller: %v", role)
		}
		requireJSONEqual(t, "implicit role", caller.jsonCommand("role", "show"), initial)
		caller.jsonCommand("unbind")
		caller.preflightError(1, "IDENTITY_REQUIRED", "identity", "show")
		caller.preflightError(1, "IDENTITY_REQUIRED", "role", "set", "must not write")
		requireJSONEqual(t, "unbound", w.jsonCommand("role", "show", "--identity", "Alice"), initial)
		peer := strings.TrimSpace(server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:", "-n", "rebound"))
		caller.jsonCommand("add", peer, "Alice")
		requireJSONEqual(t, "rebound", caller.jsonCommand("role", "show", "--identity", "Alice"), initial)
		if doc := caller.jsonCommand("preamble", "show", "Alice"); doc["preamble"] != "saved preamble" {
			t.Fatalf("preamble %v", doc)
		}
		caller.jsonCommand("rm", "Alice", "--force")
		requireJSONEqual(t, "removed", w.jsonCommand("preamble")["preambles"], []any{})
		requireJSONEqual(t, "remaining profiles", w.storedRows("SELECT content FROM role_profiles"), []map[string]any{{"content": "offline role"}})
		if got := caller.paneMarker(server, peer); got != "" {
			t.Fatalf("peer marker %q", got)
		}
	})
}

func TestUnverifiedRoleProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		caller, server := w.paneCaller()
		caller.jsonCommand("name", "Alice", "-s")
		original := caller.jsonCommand("role", "set", "preserved")
		const query = "SELECT * FROM role_profiles ORDER BY identity_id"
		profiles := w.storedRows(query)
		if len(profiles) != 1 || profiles[0]["content"] != "preserved" {
			t.Fatalf("profiles %v", profiles)
		}
		metadata := caller.changeBindingID(server, "different-binding")
		caller.preflightError(1, "IDENTITY_REQUIRED", "role", "clear")
		requireJSONEqual(t, "role", w.jsonCommand("role", "show", "--identity", "Alice"), original)
		if bound := w.storedRows("SELECT id FROM bindings"); len(bound) != 1 {
			t.Fatalf("a foreign mark ended the binding: %v", bound)
		}
		requireJSONEqual(t, "profiles", w.storedRows(query), profiles)
		requireJSONEqual(t, "pane", jsonValue(t, []byte(caller.paneMarker(server, caller.env["TMUX_PANE"]))), metadata)
	})
}

func TestRetiredRoleProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		caller, _ := w.paneCaller()
		old := caller.jsonCommand("name", "Temporary")["id"].(string)
		caller.jsonCommand("role", "set", "old role")
		caller.jsonCommand("preamble", "set", "Temporary", "old preamble")
		if doc := caller.jsonCommand("unbind"); doc["retired"] != true {
			t.Fatalf("unbind %v", doc)
		}
		requireJSONEqual(t, "hidden", w.jsonCommand("preamble")["preambles"], []any{})
		w.preflightError(3, "NAME_NOT_FOUND", "role", "show", "--identity", "Temporary")
		if caller.jsonCommand("name", "Temporary")["id"].(string) == old {
			t.Fatal("reused retired UUID")
		}
		if role, ok := caller.jsonCommand("role", "show")["role"]; !ok || role != nil {
			t.Fatalf("fresh role %v (present %t)", role, ok)
		}
		if preamble, ok := caller.jsonCommand("preamble", "show", "Temporary")["preamble"]; !ok || preamble != nil {
			t.Fatalf("fresh preamble %v (present %t)", preamble, ok)
		}
		requireJSONEqual(t, "retired profile", w.storedRows("SELECT identity_id,content FROM role_profiles"), []map[string]any{{"identity_id": old, "content": "old role"}})
	})
}
