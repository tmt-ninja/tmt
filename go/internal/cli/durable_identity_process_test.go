package cli

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// listedIdentities is `list --json` without each row's location, address
// and driver, after the e2e withoutAddress checks: address and driver come
// together, both are null or text, an address starts with "<driver>:", and a
// live pane always has one.
func listedIdentities(t *testing.T, caller *cliProcessWorld) []map[string]any {
	t.Helper()
	var rows []map[string]any
	for _, item := range caller.jsonCommand("list")["identities"].([]any) {
		row := item.(map[string]any)
		if location, has := row["location"].(map[string]any); has {
			if location["host"] != "tmux" {
				t.Fatalf("location %v", location)
			}
			delete(row, "location")
		}
		address, hasAddress := row["address"]
		driver, hasDriver := row["driver"]
		if hasAddress != hasDriver || (address == nil) != (driver == nil) {
			t.Fatalf("address and driver disagree in %v", row)
		}
		if text, ok := address.(string); ok && !strings.HasPrefix(text, fmt.Sprint(driver)+":") {
			t.Fatalf("address %q for driver %v", text, driver)
		}
		if row["presence"] == "active" && row["pane"] != nil && address == nil {
			t.Fatalf("live pane without an address: %v", row)
		}
		delete(row, "address")
		delete(row, "driver")
		rows = append(rows, row)
	}
	return rows
}

// Ported: creates offline, binds, restarts, and rebinds one identity without
// losing its profile.
func TestDurableIdentityProcessLifecycle(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		// Fullwidth Latin and ASCII spellings are equivalent after Unicode
		// normalization, while the first spelling remains the display name.
		const name, equivalent = "Ａｌｉｃｅ", "alice"
		const profile = "Keep this profile across a tmux restart: 世界."
		const preamble = "Use the durable profile for this pane."
		// Creation is outside tmux: durable storage needs no reachable pane.
		created := w.jsonCommand("identity", "create", name)
		identity := created["identity"].(map[string]any)
		id, _ := identity["id"].(string)
		if created["created"] != true || len(id) != 36 {
			t.Fatalf("create %v", created)
		}
		requireSubset(t, identity, map[string]any{"name": name, "canonicalName": "alice", "lifetime": "saved"})
		if got := w.jsonCommand("identity", "show", equivalent); !reflect.DeepEqual(got, map[string]any{"identity": identity}) {
			t.Fatalf("show %v", got)
		}
		if got := w.jsonCommand("identity", "list"); !reflect.DeepEqual(got, map[string]any{"identities": []any{identity}}) {
			t.Fatalf("list %v", got)
		}
		requireSubset(t, w.jsonCommand("role", "set", profile, "--identity", name), map[string]any{"identity": identity, "role.content": profile})
		if got := w.jsonCommand("preamble", "set", name, preamble); !reflect.DeepEqual(got, map[string]any{"agent": name, "preamble": preamble, "status": "set"}) {
			t.Fatalf("preamble set %v", got)
		}
		caller, server := w.paneCaller()
		pane := caller.env["TMUX_PANE"]
		bound := func(c *cliProcessWorld, pane, as string) {
			t.Helper()
			want := map[string]any{"bound": true, "session": map[string]any{"unbound": nil}, "id": id, "name": name, "pane": pane, "lifetime": "saved"}
			if got := c.jsonCommand("name", as); !reflect.DeepEqual(got, want) {
				t.Fatalf("name %s: %v", as, got)
			}
		}
		bound(caller, pane, name)
		before := w.durableIdentityState()
		if len(before["identities"].([]map[string]any)) != 1 || len(before["bindings"].([]map[string]any)) != 1 ||
			before["bindings"].([]map[string]any)[0]["identity_id"] != id || len(before["profiles"].([]map[string]any)) != 1 {
			t.Fatalf("state %v", before)
		}
		if got := w.jsonCommand("identity", "create", equivalent); !reflect.DeepEqual(got, map[string]any{"identity": identity, "created": false}) {
			t.Fatalf("repeated create %v", got)
		}
		if field(w.jsonCommand("role", "show", "--identity", equivalent), "role.content") != profile ||
			!reflect.DeepEqual(w.durableIdentityState(), before) {
			t.Fatal("repeat or role show changed state")
		}
		active := listedIdentities(t, caller)
		if len(active) != 1 {
			t.Fatalf("list %v", active)
		}
		requireSubset(t, active[0], map[string]any{"id": id, "name": name, "canonicalName": "alice", "lifetime": "saved", "presence": "active", "pane": pane})
		if got := w.jsonCommand("preamble", "show", equivalent); !reflect.DeepEqual(got, map[string]any{"agent": name, "preamble": preamble}) {
			t.Fatalf("preamble show %v", got)
		}
		if got := caller.jsonCommand("unbind"); !reflect.DeepEqual(got, map[string]any{"unbound": true, "id": id, "name": name, "pane": pane, "lifetime": "saved", "retired": false}) {
			t.Fatalf("unbind %v", got)
		}
		offline := map[string]any{}
		for key, value := range identity {
			offline[key] = value
		}
		offline["presence"], offline["pane"], offline["command"] = "offline", nil, ""
		offline["session"] = map[string]any{"activity": map[string]any{"state": "unknown", "sinceMs": nil, "lastActivityMs": nil, "providers": map[string]any{}},
			"unbound": nil, "learning": nil, "startRefusal": nil}
		if got := listedIdentities(t, caller); !reflect.DeepEqual(got, []map[string]any{offline}) {
			t.Fatalf("offline list %v\nwant %v", got, offline)
		}

		// Restart: this test's tmux server goes away and a fresh one takes its place.
		server.Run("kill-server")
		restarted := tmuxtest.Start(t)
		restarted.Run("set-option", "-gw", "pane-border-status", "top")
		again := *caller
		again.env = map[string]string{}
		for key, value := range caller.env {
			again.env[key] = value
		}
		again.env["TMUX"] = restarted.Socket + "," + strings.TrimSpace(restarted.Run("display-message", "-p", "#{pid}")) + ",0"
		again.env["TMUX_PANE"] = strings.TrimSpace(restarted.Run("display-message", "-p", "#{pane_id}"))
		bound(&again, again.env["TMUX_PANE"], equivalent)
		if field(w.jsonCommand("role", "show", "--identity", name), "role.content") != profile {
			t.Fatal("profile lost across the restart")
		}
		if got := w.jsonCommand("preamble", "show", name); !reflect.DeepEqual(got, map[string]any{"agent": name, "preamble": preamble}) {
			t.Fatalf("preamble after restart %v", got)
		}
		listed := listedIdentities(t, &again)
		if len(listed) != 1 {
			t.Fatalf("list after restart %v", listed)
		}
		requireSubset(t, listed[0], map[string]any{"id": id, "name": name, "canonicalName": "alice", "lifetime": "saved", "presence": "active", "pane": again.env["TMUX_PANE"]})
		final := w.durableIdentityState()
		bindings := final["bindings"].([]map[string]any)
		if !reflect.DeepEqual(final["identities"], before["identities"]) || !reflect.DeepEqual(final["profiles"], before["profiles"]) ||
			len(bindings) != 1 || bindings[0]["identity_id"] != id || bindings[0]["pane_id"] != again.env["TMUX_PANE"] {
			t.Fatalf("final state %v", final)
		}
	})
}
