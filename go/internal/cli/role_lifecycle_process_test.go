package cli

import (
	"reflect"
	"strings"
	"testing"
)

func (w *cliProcessWorld) storedProfiles() []map[string]any {
	w.t.Helper()
	return w.rows("SELECT identity_id, content, updated_at FROM role_profiles ORDER BY identity_id")
}

// requireTripwireCalibrated is the e2e guard calibration: offline commands
// left the private tmux tripwire untouched, and a command that needs tmux
// trips it.
func (w *cliProcessWorld) requireTripwireCalibrated() {
	w.t.Helper()
	w.requireNoTmux()
	w.run("list", "--json")
	if !strings.Contains(string(mustRead(w.t, w.tripwire)), "list-") {
		w.t.Fatalf("tripwire log %q", mustRead(w.t, w.tripwire))
	}
}

// Ported: durable role profiles (role-lifecycle.e2e).
func TestRoleLifecycleProcess(t *testing.T) {
	t.Parallel()
	// Ported: preserves one identity profile through unbind, pane death,
	// restart, and rebind.
	t.Run("profile survives unbind, pane death, restart and rebind", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			alice, agent, base := w.agentWorld(nil)
			alice.jsonCommand("name", "Alice", "-s")
			empty := alice.jsonCommand("role", "show")
			if v, ok := empty["role"]; !ok || v != nil {
				t.Fatalf("empty role %v", empty)
			}
			const content = "# Reviewer\n\tPreserve evidence.\n"
			assigned := alice.jsonCommand("role", "set", content)
			if !reflect.DeepEqual(assigned["identity"], empty["identity"]) || field(assigned, "role.content") != content ||
				!strings.HasPrefix(field(assigned, "role.updatedAt").(string), "20") {
				t.Fatalf("assigned %v", assigned)
			}
			talk := alice.jsonCommand("talk", "Alice", "profile-not-injected", "--timeout", "5")
			message := agent.file(talk["requestId"].(string) + ".message")
			if !strings.Contains(message, "profile-not-injected") || strings.Contains(message, "Preserve evidence.") {
				t.Fatalf("delivered %q", message)
			}
			showOffline := func(name string) map[string]any { return w.jsonCommand("role", "show", "--identity", name) }
			peer := w.mockAgent(base, agent.server, nil)
			alice.jsonCommand("add", peer.pane, "Bob")
			bob := alice.jsonCommand("role", "set", "Independent profile", "--identity", "Bob")
			before := w.storedProfiles()
			if len(before) != 2 {
				t.Fatalf("profiles %v", before)
			}
			alice.jsonCommand("unbind")
			requireJSONEqual(t, "offline after unbind", showOffline("ALICE"), assigned)
			requireJSONEqual(t, "profiles after unbind", w.storedProfiles(), before)
			replacement := w.mockAgent(base, agent.server, nil)
			alice.jsonCommand("add", replacement.pane, "alice")
			agent.server.Run("kill-pane", "-t", replacement.pane)
			requireJSONEqual(t, "offline after pane death", showOffline("Alice"), assigned)
			// Restart: this server goes away and a fresh one takes its place.
			agent.server.Run("kill-server")
			requireJSONEqual(t, "Alice after restart", showOffline("Alice"), assigned)
			requireJSONEqual(t, "Bob after restart", showOffline("Bob"), bob)
			again, restarted, _ := w.agentWorld(nil)
			again.jsonCommand("name", "alice")
			requireJSONEqual(t, "role after rebind", again.jsonCommand("role", "show"), assigned)
			for range 2 {
				requireJSONEqual(t, "clear", again.jsonCommand("role", "clear"), map[string]any{"identity": assigned["identity"], "role": nil})
			}
			requireJSONEqual(t, "profiles after clear", w.storedProfiles(), []map[string]any{{
				"identity_id": field(bob, "identity.id"), "content": field(bob, "role.content"), "updated_at": field(bob, "role.updatedAt")}})
			whoami := again.jsonCommand("whoami")
			delete(whoami, "callerKind") // Go only (#7421); native omits it.
			requireJSONEqual(t, "whoami", whoami, map[string]any{"interfaceKind": "container", "sessionState": "unknown", "bound": true, "session": map[string]any{"unbound": nil},
				"id": field(assigned, "identity.id"), "name": "Alice", "pane": restarted.pane, "lifetime": "saved"})
			requireJSONEqual(t, "Bob at the end", showOffline("Bob"), bob)
			w.requireNoTmux()
		})
	})

	// Ported: keeps explicit roles offline while rejecting unrelated
	// implicit callers after discovery.
	t.Run("explicit roles offline, implicit callers refused", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, server := w.catCaller()
			if result := caller.run("role", "set", "inline", "--file", "file.md", "--json"); result.ExitCode != 1 {
				t.Fatalf("inline and file %+v %q", result, result.Stdout)
			}
			w.requireNoDatabase()
			w.preflightError(3, "NAME_NOT_FOUND", "role", "show", "--identity", "missing")
			outside := caller.outside()
			outside.preflightError(1, "IDENTITY_REQUIRED", "role", "show")
			caller.preflightError(1, "IDENTITY_REQUIRED", "role", "show")
			caller.jsonCommand("name", "Empty")
			pane := caller.env["TMUX_PANE"]
			metadata, profiles := w.paneMarker(server, pane), w.storedProfiles()
			outside.preflightError(1, "IDENTITY_REQUIRED", "role", "show")
			if w.paneMarker(server, pane) != metadata || !reflect.DeepEqual(w.storedProfiles(), profiles) {
				t.Fatal("outside role show changed state")
			}
			if got := w.jsonCommand("role", "show", "--identity", "Empty"); got["role"] != nil {
				t.Fatalf("Empty role %v", got)
			}
			w.requireTripwireCalibrated()
		})
	})
}
