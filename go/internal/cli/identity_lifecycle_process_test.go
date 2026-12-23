//go:build darwin || linux

package cli

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// boundProjection is the bind document for name on pane.
func (w *cliProcessWorld) boundProjection(name, pane, lifetime string) map[string]any {
	w.t.Helper()
	return map[string]any{"bound": true, "id": w.identityIDNamed(name), "name": name, "pane": pane,
		"lifetime": lifetime, "session": map[string]any{"unbound": nil}}
}

// talkToIdentity talks to name and requires exactly one delivery to agent
// and none to the others.
func talkToIdentity(t *testing.T, caller *cliProcessWorld, name string, agent *mockAgent, others []*mockAgent, message string) {
	t.Helper()
	out := caller.jsonCommand("talk", name, message, "--timeout", "10")
	id, _ := out["requestId"].(string)
	requireSubset(t, out, map[string]any{"target": name, "identity.name": name, "status": "completed"})
	if response, _ := out["response"].(string); !strings.Contains(response, "mock-agent response: "+message) {
		t.Fatalf("talk %v", out)
	}
	agent.waitEvent("submitted", id)
	if agent.count("request", id) != 1 || agent.count("submitted", id) != 1 || agent.file(id+".message") != message {
		t.Fatalf("%s delivery %q", name, agent.events())
	}
	for _, other := range others {
		if other.inputLines(message) != 0 {
			t.Fatalf("%q reached pane %s", message, other.pane)
		}
	}
}

// liveRow is the list row of an active temporary identity on a mock pane.
func (w *cliProcessWorld) liveRow(server *tmuxtest.Server, name, pane string) map[string]any {
	w.t.Helper()
	read := func(format string) string {
		return strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, format))
	}
	return map[string]any{"name": name, "id": w.identityIDNamed(name), "lifetime": "temporary", "presence": "active",
		"canonicalName": strings.ToLower(name), "pane": pane, "target": paneTarget(server, pane),
		"cwd": read("#{pane_current_path}"), "command": read("#{pane_current_command}"),
		"session": map[string]any{"activity": unknownActivity, "unbound": nil, "learning": nil, "startRefusal": nil}}
}

func offlineRow(id, name, lifetime string) map[string]any {
	return map[string]any{"id": id, "name": name, "canonicalName": strings.ToLower(name), "lifetime": lifetime,
		"presence": "offline", "pane": nil, "command": "",
		"session": map[string]any{"activity": unknownActivity, "unbound": nil, "learning": nil, "startRefusal": nil}}
}

// withoutVerification drops last_verified_at and sorts bindings by id, like
// the e2e withoutVerificationTimestamp.
func withoutVerification(rows any) []map[string]any {
	var out []map[string]any
	for _, row := range rows.([]map[string]any) {
		copied := map[string]any{}
		for key, value := range row {
			if key != "last_verified_at" {
				copied[key] = value
			}
		}
		out = append(out, copied)
	}
	slices.SortFunc(out, func(a, b map[string]any) int { return strings.Compare(a["id"].(string), b["id"].(string)) })
	return out
}

func (w *cliProcessWorld) waitPaneGone(server *tmuxtest.Server, pane string) {
	w.t.Helper()
	waitForPrivateFake(w.t, w.t.Context(), func() (bool, error) {
		return !slices.Contains(strings.Fields(server.Run("list-panes", "-a", "-F", "#{pane_id}")), pane), nil
	})
}

func (w *cliProcessWorld) markerObject(server *tmuxtest.Server, pane string) map[string]any {
	w.t.Helper()
	var marker map[string]any
	if err := json.Unmarshal([]byte(w.paneMarker(server, pane)), &marker); err != nil {
		w.t.Fatalf("marker of %s: %v", pane, err)
	}
	return marker
}

// Ported: global identity lifecycle (identity-lifecycle.e2e).
func TestIdentityLifecycleProcess(t *testing.T) {
	t.Parallel()
	// Ported: runs the real name/this/whoami/unbind lifecycle with human and
	// JSON contracts.
	t.Run("name this whoami unbind", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, base := w.agentWorld(nil)
			server, pane := self.server, self.pane
			peer := w.mockAgent(base, server, nil)
			caller.jsonCommand("add", peer.pane, "Peer")
			peerMarker, peerList := w.paneMarker(server, peer.pane), listedIdentities(t, caller)
			unboundWhoami := func() {
				t.Helper()
				code, doc := w.humanWhoami(caller)
				requireJSONEqual(t, "unbound whoami", map[string]any{"code": code, "doc": doc}, map[string]any{"code": 0,
					"doc": map[string]any{"bound": false, "pane": pane, "interfaceKind": "container", "sessionState": "unknown"}})
			}
			unboundWhoami()
			requireHuman := func(want string, exact bool, args ...string) {
				t.Helper()
				result := caller.run(args...)
				if result.ExitCode != 0 || len(result.Stderr) != 0 || (exact && string(result.Stdout) != want) || !strings.Contains(string(result.Stdout), want) {
					t.Fatalf("%q: exit %d %q %q", args, result.ExitCode, result.Stdout, result.Stderr)
				}
			}
			requireHuman("Pane "+pane+" is unbound", false, "whoami")
			named := caller.jsonCommand("name", "Lifecycle")
			initial := w.boundProjection("Lifecycle", pane, "temporary")
			requireJSONEqual(t, "name", named, initial)
			requireHuman("Bound temporary identity 'Lifecycle' on pane "+pane, false, "name", "Lifecycle")
			requireHuman("Lifecycle (temporary) on pane "+pane+"\n", true, "whoami")
			code, doc := w.humanWhoami(caller)
			want := map[string]any{"interfaceKind": "container", "sessionState": "unknown"}
			for key, value := range initial {
				want[key] = value
			}
			requireJSONEqual(t, "bound whoami", map[string]any{"code": code, "doc": doc}, map[string]any{"code": 0, "doc": want})
			requireJSONEqual(t, "unbind", caller.jsonCommand("unbind"), map[string]any{"unbound": true, "id": initial["id"],
				"name": "Lifecycle", "pane": pane, "lifetime": "temporary", "retired": true})
			rebound := caller.jsonCommand("this", "Lifecycle")
			reboundWant := w.boundProjection("Lifecycle", pane, "temporary")
			requireJSONEqual(t, "this", rebound, reboundWant)
			if reboundWant["id"] == initial["id"] {
				t.Fatal("a retired temporary identity was reused")
			}
			requireHuman("Bound temporary identity 'Lifecycle' on pane "+pane, false, "this", "Lifecycle")
			beforeList, beforeMarker := listedIdentities(t, caller), w.paneMarker(server, pane)
			conflict := map[string]any{"error": map[string]any{"code": "PANE_ALREADY_BOUND", "message": "Pane is already bound to another name."}}
			for _, command := range []string{"name", "this"} {
				result := caller.run(command, "Conflict", "--json")
				if result.ExitCode != 5 || len(result.Stderr) != 0 {
					t.Fatalf("%s conflict %+v", command, result)
				}
				requireJSONEqual(t, command+" conflict", w.documentOf(result, nil), conflict)
			}
			// A refused bind leaves no never-bound temporary identity behind.
			if w.paneMarker(server, pane) != beforeMarker {
				t.Fatal("conflict changed the marker")
			}
			requireJSONEqual(t, "list after conflicts", listedIdentities(t, caller), beforeList)
			requireHuman("Unbound 'Lifecycle' from pane "+pane, false, "unbind")
			repeated := caller.run("unbind", "--json")
			if repeated.ExitCode != 1 {
				t.Fatalf("repeated unbind %+v", repeated)
			}
			requireJSONEqual(t, "repeated unbind", w.documentOf(repeated, nil), map[string]any{"error": map[string]any{
				"code": "UNBOUND_PANE", "message": "Pane has no active global name."}})
			if w.paneMarker(server, peer.pane) != peerMarker {
				t.Fatal("peer marker changed")
			}
			requireJSONEqual(t, "final list", listedIdentities(t, caller), peerList)
			unboundWhoami()
		})
	})

	// Ported: accepts every pane target form, normalizes names, is
	// idempotent, and preserves failed state.
	t.Run("pane target forms", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, base := w.agentWorld(nil)
			server := self.server
			alpha, beta, gamma := w.mockAgent(base, server, nil), w.mockAgent(base, server, nil), w.mockAgent(base, server, nil)
			betaTarget, gammaTarget := paneTarget(server, beta.pane), paneTarget(server, gamma.pane)
			alphaAdd := caller.jsonCommand("add", alpha.pane, "  Alpha  ")
			requireJSONEqual(t, "alpha", alphaAdd, w.boundProjection("Alpha", alpha.pane, "temporary"))
			requireJSONEqual(t, "beta", caller.jsonCommand("add", betaTarget[strings.Index(betaTarget, ":")+1:], "Beta"),
				w.boundProjection("Beta", beta.pane, "temporary"))
			requireJSONEqual(t, "gamma", caller.jsonCommand("add", gammaTarget, "Gamma"), w.boundProjection("Gamma", gamma.pane, "temporary"))
			for name, agent := range map[string]*mockAgent{"Alpha": alpha, "Beta": beta, "Gamma": gamma} {
				requireSubset(t, w.markerObject(server, agent.pane), map[string]any{"version": float64(1),
					"globalIdentity.name": name, "globalIdentity.canonicalName": strings.ToLower(name)})
			}
			beforeList, beforeMarker := listedIdentities(t, caller), w.paneMarker(server, alpha.pane)
			requireJSONEqual(t, "idempotent", caller.jsonCommand("add", alpha.pane, " ＡＬＰＨＡ "), alphaAdd)
			if w.paneMarker(server, alpha.pane) != beforeMarker {
				t.Fatal("idempotent add rewrote the marker")
			}
			requireJSONEqual(t, "list after idempotent add", listedIdentities(t, caller), beforeList)
			markers := func() []string {
				return []string{w.paneMarker(server, alpha.pane), w.paneMarker(server, beta.pane), w.paneMarker(server, gamma.pane), w.paneMarker(server, self.pane)}
			}
			beforeMarkers := markers()
			for _, step := range []struct{ pane, name, code, message string }{
				{alpha.pane, "Other", "PANE_ALREADY_BOUND", "Pane is already bound to another name."},
				{self.pane, " ＡＬＰＨＡ ", "NAME_ALREADY_ACTIVE", "Name is already active on another pane."},
			} {
				result := caller.run("add", step.pane, step.name, "--json")
				if result.ExitCode != 5 {
					t.Fatalf("%s %+v", step.code, result)
				}
				requireJSONEqual(t, step.code, w.documentOf(result, nil), map[string]any{"error": map[string]any{"code": step.code, "message": step.message}})
			}
			requireJSONEqual(t, "list after conflicts", listedIdentities(t, caller), beforeList)
			requireJSONEqual(t, "markers after conflicts", markers(), beforeMarkers)
		})
	})

	// Ported: rejects empty, control-character, and pane-shaped names
	// without side effects.
	t.Run("invalid names", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, _ := w.agentWorld(nil)
			beforeList, beforeMarker := listedIdentities(t, caller), w.paneMarker(self.server, self.pane)
			const control, paneShaped = "Identity name must not be empty or contain control characters.", "Identity name must not look like a pane target."
			for _, step := range []struct{ name, message string }{
				{"", control}, {"   ", control}, {"bad\x01name", control},
				{"%99999", paneShaped}, {"0.0", paneShaped}, {"t:0.0", paneShaped},
			} {
				result := caller.run("add", self.pane, step.name, "--json")
				if result.ExitCode != 1 {
					t.Fatalf("%q %+v", step.name, result)
				}
				requireJSONEqual(t, step.name, w.documentOf(result, nil), map[string]any{"error": map[string]any{"code": "INVALID_NAME", "message": step.message}})
				requireJSONEqual(t, "list", listedIdentities(t, caller), beforeList)
				if w.paneMarker(self.server, self.pane) != beforeMarker {
					t.Fatalf("%q changed the marker", step.name)
				}
			}
		})
	})

	// Ported: retains bound IDs and routes to the right PID across join,
	// break, and swap.
	t.Run("join break swap", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, base := w.agentWorld(nil)
			server := self.server
			alpha, beta := w.mockAgent(base, server, nil), w.mockAgent(base, server, nil)
			caller.jsonCommand("add", alpha.pane, "Alpha")
			caller.jsonCommand("add", beta.pane, "Beta")
			alphaMarker, betaMarker := w.paneMarker(server, alpha.pane), w.paneMarker(server, beta.pane)
			alphaInitial, betaInitial := paneTarget(server, alpha.pane), paneTarget(server, beta.pane)
			markersKept := func() {
				t.Helper()
				if w.paneMarker(server, alpha.pane) != alphaMarker || w.paneMarker(server, beta.pane) != betaMarker {
					t.Fatal("pane movement changed a marker")
				}
			}
			server.Run("join-pane", "-s", alpha.pane, "-t", beta.pane)
			joined := paneTarget(server, alpha.pane)
			markersKept()
			listedTarget := ""
			for _, row := range listedIdentities(t, caller) {
				if row["pane"] == alpha.pane {
					listedTarget, _ = row["target"].(string)
				}
			}
			if joined == alphaInitial || listedTarget != joined {
				t.Fatalf("joined %s (initial %s), listed %s", joined, alphaInitial, listedTarget)
			}
			talkToIdentity(t, caller, "Alpha", alpha, []*mockAgent{beta}, "after-join-alpha")
			server.Run("break-pane", "-s", alpha.pane, "-d")
			if paneTarget(server, alpha.pane) == joined {
				t.Fatal("break-pane kept the target")
			}
			markersKept()
			talkToIdentity(t, caller, "Alpha", alpha, []*mockAgent{beta}, "after-break-alpha")
			alphaBefore, betaBefore := paneTarget(server, alpha.pane), paneTarget(server, beta.pane)
			server.Run("swap-pane", "-s", alpha.pane, "-t", beta.pane)
			if paneTarget(server, alpha.pane) != betaBefore || paneTarget(server, beta.pane) != alphaBefore {
				t.Fatal("swap-pane did not exchange targets")
			}
			markersKept()
			talkToIdentity(t, caller, "Alpha", alpha, []*mockAgent{beta}, "after-swap-alpha")
			talkToIdentity(t, caller, "Beta", beta, []*mockAgent{alpha}, "after-swap-beta")
			if paneTarget(server, alpha.pane) == alphaInitial || paneTarget(server, beta.pane) == betaInitial {
				t.Fatal("a pane kept its initial target")
			}
		})
	})

	// Ported: distinguishes name and pane disappearance after kill-pane while
	// preserving peers.
	t.Run("kill-pane", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, base := w.agentWorld(nil)
			server := self.server
			gone, peer := w.mockAgent(base, server, nil), w.mockAgent(base, server, nil)
			caller.jsonCommand("add", gone.pane, "Gone")
			caller.jsonCommand("add", peer.pane, "Peer")
			peerMarker := w.paneMarker(server, peer.pane)
			server.Run("kill-pane", "-t", gone.pane)
			w.waitPaneGone(server, gone.pane)
			requireJSONEqual(t, "list", listedIdentities(t, caller), []map[string]any{w.liveRow(server, "Peer", peer.pane)})
			if w.paneMarker(server, peer.pane) != peerMarker {
				t.Fatal("peer marker changed")
			}
			caller.requireExactJSONError(3, "NAME_NOT_FOUND", "Identity 'Gone' was not found.", "talk", "Gone", "must-not-send")
			caller.requireExactJSONError(3, "PANE_NOT_FOUND", "Pane target '"+gone.pane+"' was not found.", "check", gone.pane)
			talkToIdentity(t, caller, "Peer", peer, nil, "peer-still-routes")
		})
	})

	// Ported: does not resurrect identities after a real tmux-server restart.
	t.Run("server restart", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, base := w.agentWorld(nil)
			server := self.server
			secondary := w.mockAgent(base, server, nil)
			caller.jsonCommand("add", self.pane, "BeforeRestart")
			caller.jsonCommand("add", secondary.pane, "SecondaryBeforeRestart")
			var names []any
			for _, row := range listedIdentities(t, caller) {
				names = append(names, row["name"])
			}
			requireJSONEqual(t, "names", names, []any{"BeforeRestart", "SecondaryBeforeRestart"})
			oldPID := server.Run("display-message", "-p", "#{pid}")
			w.restartServer(server)
			restarted, _ := w.paneCallerOn(server)
			pane := restarted.env["TMUX_PANE"]
			if server.Run("display-message", "-p", "#{pid}") == oldPID || pane == secondary.pane {
				t.Fatal("the server did not restart")
			}
			if rows := listedIdentities(t, restarted); len(rows) != 0 {
				t.Fatalf("resurrected %v", rows)
			}
			code, doc := w.humanWhoami(restarted)
			requireJSONEqual(t, "whoami", map[string]any{"code": code, "doc": doc}, map[string]any{"code": 0, "doc": map[string]any{
				"bound": false, "pane": pane, "interfaceKind": "container", "sessionState": "unknown"}})
			restarted.requireExactJSONError(3, "PANE_NOT_FOUND", "Pane target '"+secondary.pane+"' was not found.", "check", secondary.pane)
			restarted.requireExactJSONError(3, "NAME_NOT_FOUND", "Identity 'BeforeRestart' was not found.", "talk", "BeforeRestart", "must-not-send")
			restarted.jsonCommand("add", pane, "AfterRestart")
			requireJSONEqual(t, "list", listedIdentities(t, restarted), []map[string]any{w.liveRow(server, "AfterRestart", pane)})
		})
	})

	// Ported: preserves a durable identity across pane death and a later
	// rebind.
	t.Run("durable across pane death", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, base := w.agentWorld(nil)
			server := self.server
			gone := w.mockAgent(base, server, nil)
			caller.jsonCommand("add", gone.pane, "Durable", "-s")
			id := w.identityIDNamed("Durable")
			server.Run("kill-pane", "-t", gone.pane)
			w.waitPaneGone(server, gone.pane)
			requireJSONEqual(t, "list", listedIdentities(t, caller), []map[string]any{offlineRow(id, "Durable", "saved")})
			if w.identityIDNamed("durable") != id || len(w.rows("SELECT id FROM bindings")) != 0 {
				t.Fatal("pane death changed the identity or kept its binding")
			}
			replacement := w.mockAgent(base, server, nil)
			caller.jsonCommand("add", replacement.pane, "durable")
			if w.identityIDNamed("durable") != id {
				t.Fatal("rebind replaced the identity")
			}
		})
	})

	// Ported: ignores old and malformed pane markers without backfilling,
	// then supports explicit rebinding.
	t.Run("old and malformed markers", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, base := w.agentWorld(nil)
			server := self.server
			old, colliding, malformed := w.mockAgent(base, server, nil), w.mockAgent(base, server, nil), w.mockAgent(base, server, nil)
			caller.jsonCommand("name", "Healthy")
			caller.jsonCommand("role", "set", "Keep the healthy profile.")
			legacy := w.sandbox + "/tmux-team.json"
			const legacyBytes = "{\n  \"legacy-file\": {\"pane\": \"%999\", \"remark\": \"keep\"}\n}\n"
			writeFixture(t, legacy, legacyBytes)
			for agent, marker := range map[*mockAgent]string{
				old:       `{"version":1,"globalIdentity":{"name":"LegacyOnly","canonicalName":"legacyonly"}}`,
				colliding: `{"version":1,"globalIdentity":{"name":"LEGACYONLY","canonicalName":"legacyonly"}}`,
				malformed: `{"version":1,"globalIdentity":{"name":42,"canonicalName":"malformed"}}`,
			} {
				server.Run("set-option", "-p", "-t", agent.pane, w.agentOption(), marker)
			}
			markers := func() []string {
				return []string{w.paneMarker(server, old.pane), w.paneMarker(server, colliding.pane), w.paneMarker(server, malformed.pane)}
			}
			beforeMarkers, before := markers(), w.durableIdentityState()
			kept := func(label string) {
				t.Helper()
				if string(mustRead(t, legacy)) != legacyBytes {
					t.Fatalf("%s: legacy file changed", label)
				}
			}
			for range 2 {
				rows := listedIdentities(t, caller)
				healthy := w.liveRow(server, "Healthy", self.pane)
				if len(rows) != 1 {
					t.Fatalf("list %v", rows)
				}
				for _, key := range []string{"name", "canonicalName", "pane", "target", "cwd", "command", "session"} {
					requireJSONEqual(t, "healthy "+key, rows[0][key], healthy[key])
				}
				requireJSONEqual(t, "markers", markers(), beforeMarkers)
				kept("list")
			}
			after := w.durableIdentityState()
			requireJSONEqual(t, "identities", after["identities"], before["identities"])
			requireJSONEqual(t, "bindings", withoutVerification(after["bindings"]), withoutVerification(before["bindings"]))
			requireJSONEqual(t, "profiles", after["profiles"], before["profiles"])
			for _, step := range []struct {
				name    string
				agent   *mockAgent
				message string
			}{{"LegacyOnly", old, "legacy-name-must-not-route"}, {"LEGACYONLY", colliding, "legacy-collision-must-not-route"},
				{"Malformed", malformed, "malformed-marker-must-not-route"}} {
				result := caller.run("talk", step.name, step.message, "--json")
				if result.ExitCode != 3 || field(w.documentOf(result, nil), "error.code") != "NAME_NOT_FOUND" || step.agent.inputLines(step.message) != 0 {
					t.Fatalf("%s: %+v", step.name, result)
				}
			}
			talkToIdentity(t, caller, "Healthy", self, []*mockAgent{old, colliding, malformed}, "healthy-causal-routing")
			requireJSONEqual(t, "explicit", caller.jsonCommand("add", old.pane, "FreshExplicit"), w.boundProjection("FreshExplicit", old.pane, "temporary"))
			requireJSONEqual(t, "other markers", markers()[1:], beforeMarkers[1:])
			kept("explicit add")
			talkToIdentity(t, caller, "FreshExplicit", old, []*mockAgent{self, colliding, malformed}, "fresh-explicit-routing")
		})
	})

	// A binding whose mark was damaged stays until a person ends it (#8844);
	// that ends only this binding, not its identity, profile or healthy peer.
	t.Run("malformed durable metadata", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, base := w.agentWorld(nil)
			server := self.server
			affected, peer := w.mockAgent(base, server, nil), w.mockAgent(base, server, nil)
			caller.jsonCommand("name", "HealthyCurrent")
			caller.jsonCommand("role", "set", "Healthy current profile.")
			caller.jsonCommand("add", peer.pane, "HealthyPeer")
			caller.jsonCommand("role", "set", "Retain this peer profile.", "--identity", "HealthyPeer")
			caller.jsonCommand("add", affected.pane, "MalformedCurrent")
			caller.jsonCommand("role", "set", "Retain this affected identity profile.", "--identity", "MalformedCurrent")
			marker := w.markerObject(server, affected.pane)
			marker["globalIdentity"].(map[string]any)["name"] = nil
			encoded, _ := json.Marshal(marker)
			server.Run("set-option", "-p", "-t", affected.pane, w.agentOption(), string(encoded))
			markers := func() []string {
				return []string{w.paneMarker(server, self.pane), w.paneMarker(server, affected.pane), w.paneMarker(server, peer.pane)}
			}
			beforeMarkers, before := markers(), w.durableIdentityState()
			affectedID := w.identityIDNamed("MalformedCurrent")
			contested := offlineRow(affectedID, "MalformedCurrent", "temporary")
			contested["presence"] = "unknown"
			contested["conflict"] = map[string]any{"pane": affected.pane, "nextStep": w.binary + " name MalformedCurrent"}
			for range 2 {
				rows := listedIdentities(t, caller)
				var names []any
				var affectedRow map[string]any
				for _, row := range rows {
					names = append(names, row["name"])
					if row["name"] == "MalformedCurrent" {
						affectedRow = row
					}
				}
				requireJSONEqual(t, "names", names, []any{"HealthyCurrent", "HealthyPeer", "MalformedCurrent"})
				requireJSONEqual(t, "affected row", affectedRow, contested)
				requireJSONEqual(t, "markers", markers(), beforeMarkers)
			}
			requireJSONEqual(t, "kept bindings", withoutVerification(w.durableIdentityState()["bindings"]), withoutVerification(before["bindings"]))
			caller.withPane(affected.pane).jsonCommand("unbind")
			requireJSONEqual(t, "markers after unbind", markers(), beforeMarkers)
			after := w.durableIdentityState()
			requireJSONEqual(t, "identities", after["identities"], before["identities"])
			requireJSONEqual(t, "profiles", after["profiles"], before["profiles"])
			var healthy []map[string]any
			for _, row := range withoutVerification(before["bindings"]) {
				if row["identity_id"] != affectedID {
					healthy = append(healthy, row)
				}
			}
			requireJSONEqual(t, "bindings", withoutVerification(after["bindings"]), healthy)
			// Once the binding is ended, ordinary talk uses the
			// unbound foreground waiter; bound the probe.
			waiting := caller.run("talk", "MalformedCurrent", "unbound-wait-must-not-route", "--timeout", "20ms", "--json")
			waitingDoc := w.documentOf(waiting, nil)
			suggestion, _ := field(waitingDoc, "error.suggestion").(string)
			if waiting.ExitCode != 4 || waitingDoc["status"] != "timeout" || field(waitingDoc, "error.code") != "TIMEOUT" ||
				!strings.Contains(suggestion, w.binary+" inbox --identity '"+affectedID+"' --json") {
				t.Fatalf("waiting talk exit %d %v", waiting.ExitCode, waitingDoc)
			}
			queued := caller.jsonCommand("talk", "MalformedCurrent", "affected-must-not-route", "--detach")
			requireSubset(t, queued, map[string]any{"status": "queued", "offline": true, "recipientIdentityId": affectedID,
				"notification": "not_attempted", "waitingFor": "recipient_inbox_pull"})
			for _, id := range []any{waitingDoc["requestId"], queued["requestId"]} {
				requireJSONEqual(t, "attempt", attemptOf(t, w.rows("SELECT request_id, recipient_identity_id, status, wait_active, wake_state FROM request_attempts"), id.(string)),
					map[string]any{"request_id": id, "recipient_identity_id": affectedID, "status": "queued", "wait_active": int64(0), "wake_state": "not_attempted"})
			}
			for _, message := range []string{"unbound-wait-must-not-route", "affected-must-not-route"} {
				for _, agent := range []*mockAgent{self, affected, peer} {
					if agent.inputLines(message) != 0 {
						t.Fatalf("%q reached %s", message, agent.pane)
					}
				}
			}
			talkToIdentity(t, caller, "HealthyCurrent", self, []*mockAgent{peer, affected}, "healthy-peer")
			talkToIdentity(t, caller, "HealthyPeer", peer, []*mockAgent{self, affected}, "peer-healthy")
		})
	})
}

// requireExactJSONError runs args with --json and requires exactly the
// error document {code, message} and the exit status.
func (w *cliProcessWorld) requireExactJSONError(status int, code, message string, args ...string) {
	w.t.Helper()
	result := w.run(append(args, "--json")...)
	if result.ExitCode != status || len(result.Stderr) != 0 {
		w.t.Fatalf("%q: %+v", args, result)
	}
	requireJSONEqual(w.t, strings.Join(args, " "), w.documentOf(result, nil), map[string]any{"error": map[string]any{"code": code, "message": message}})
}
