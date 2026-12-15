//go:build darwin || linux

package cli

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// serverSide is one private tmux server whose first pane runs the mock
// agent, with the caller in that pane.
type serverSide struct {
	caller *cliProcessWorld
	server *tmuxtest.Server
	agent  *mockAgent
	pane   string
	pid    int
}

// twoServers starts two servers sharing this world's storage, whose agent
// panes have the same pane ID.
func (w *cliProcessWorld) twoServers() (serverSide, serverSide) {
	w.t.Helper()
	side := func() serverSide {
		base, server := w.paneCaller()
		pane := base.env["TMUX_PANE"]
		agent := w.mockAgentAt(pane, base, server, nil)
		pid, err := strconv.Atoi(strings.TrimSpace(server.Run("display-message", "-p", "#{pid}")))
		if err != nil {
			w.t.Fatal(err)
		}
		return serverSide{agent.caller(base), server, agent, pane, pid}
	}
	a, b := side(), side()
	if a.pane != b.pane || a.server.Socket == b.server.Socket || a.pid == b.pid {
		w.t.Fatalf("servers: %s %s %s / %s %s %s", a.pane, a.server.Socket, strconv.Itoa(a.pid), b.pane, b.server.Socket, strconv.Itoa(b.pid))
	}
	return a, b
}

// requireVerifiedNotEarlier checks that each binding's last_verified_at did
// not move backwards.
func requireVerifiedNotEarlier(t *testing.T, before, after []map[string]any) {
	t.Helper()
	prior := map[any]map[string]any{}
	for _, row := range before {
		prior[row["id"]] = row
	}
	for _, row := range after {
		old, ok := prior[row["id"]]
		if !ok {
			t.Fatalf("binding %v is new", row["id"])
		}
		was, err1 := time.Parse(time.RFC3339Nano, old["last_verified_at"].(string))
		now, err2 := time.Parse(time.RFC3339Nano, row["last_verified_at"].(string))
		if err1 != nil || err2 != nil || now.Before(was) {
			t.Fatalf("verification time %v -> %v (%v %v)", old["last_verified_at"], row["last_verified_at"], err1, err2)
		}
	}
}

func bindingsOnSocket(state map[string]any, socket string) []map[string]any {
	var rows []map[string]any
	for _, row := range state["bindings"].([]map[string]any) {
		if row["socket_path"] == socket {
			rows = append(rows, row)
		}
	}
	return rows
}

func bindingsOf(state map[string]any, identity any) []map[string]any {
	var rows []map[string]any
	for _, row := range state["bindings"].([]map[string]any) {
		if row["identity_id"] == identity {
			rows = append(rows, row)
		}
	}
	return rows
}

// requireUnchangedState compares identities and profiles exactly and
// bindings without their verification time, which must not move back.
func requireUnchangedState(t *testing.T, label string, before, after map[string]any) {
	t.Helper()
	requireJSONEqual(t, label+" identities", after["identities"], before["identities"])
	requireJSONEqual(t, label+" profiles", after["profiles"], before["profiles"])
	requireJSONEqual(t, label+" bindings", withoutVerification(after["bindings"]), withoutVerification(before["bindings"]))
	requireVerifiedNotEarlier(t, before["bindings"].([]map[string]any), after["bindings"].([]map[string]any))
}

func boundWhoami(id any, name, pane, lifetime string) map[string]any {
	return map[string]any{"code": 0, "doc": map[string]any{"interfaceKind": "container", "sessionState": "unknown", "bound": true,
		"session": map[string]any{"unbound": nil}, "id": id, "name": name, "pane": pane, "lifetime": lifetime}}
}

// Ported: global identities across isolated tmux servers
// (multi-server.e2e). Its cleanup self-test stays in TypeScript.
func TestMultiServerProcess(t *testing.T) {
	t.Parallel()
	// Ported: preserves grouped foreign bindings and refuses a live name
	// collision despite identical pane IDs.
	t.Run("grouped foreign binding and collision", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			a, b := w.twoServers()
			b.server.Run("new-session", "-d", "-t", "t", "-s", "grouped")
			if n := len(paneTargetRows(t, b.server, b.pane)); n != 2 {
				t.Fatalf("grouped rows %d", n)
			}
			b.caller.jsonCommand("name", "Remote")
			b.caller.jsonCommand("role", "set", "Keep the remote profile.")
			before := w.durableIdentityState()
			remoteMarker := w.paneMarker(b.server, b.pane)
			// Neither grouped session is attached: inventory keeps the first
			// listed presentation.
			remote := w.liveRow(b.server, "Remote", b.pane)
			remote["target"] = paneTargetRows(t, b.server, b.pane)[0].target
			requireJSONEqual(t, "a list", listedIdentities(t, a.caller), []map[string]any{remote})
			requireUnchangedState(t, "after list", before, w.durableIdentityState())
			a.caller.preflightError(5, "NAME_ALREADY_ACTIVE", "name", "REMOTE")
			requireUnchangedState(t, "after collision", before, w.durableIdentityState())
			if w.paneMarker(a.server, a.pane) != "" || w.paneMarker(b.server, b.pane) != remoteMarker {
				t.Fatal("collision changed a marker")
			}
			a.caller.jsonCommand("name", "Local")
			local := bindingsOnSocket(w.durableIdentityState(), a.server.Socket)
			requireJSONEqual(t, "local bindings", bindingsOnSocket(w.durableIdentityState(), a.server.Socket), local)
			requireJSONEqual(t, "b list", listedIdentities(t, b.caller), []map[string]any{w.liveRow(a.server, "Local", a.pane), remote})
			const remoteMessage = "recorded-remote-server"
			foreign := a.caller.jsonCommand("talk", "Remote", remoteMessage, "--timeout", "10")
			if foreign["status"] != "completed" || !strings.Contains(foreign["response"].(string), "mock-agent response: "+remoteMessage) {
				t.Fatalf("foreign talk %v", foreign)
			}
			b.agent.waitEvent("submitted", foreign["requestId"].(string))
			remoteRequests := b.agent.events()
			const message = "local-server-only"
			talk := a.caller.jsonCommand("talk", "Local", message, "--timeout", "10")
			if talk["status"] != "completed" || !strings.Contains(talk["response"].(string), "mock-agent response: "+message) {
				t.Fatalf("local talk %v", talk)
			}
			a.agent.waitEvent("submitted", talk["requestId"].(string))
			if a.agent.count("request", foreign["requestId"].(string)) != 0 || !slices.Equal(b.agent.events(), remoteRequests) {
				t.Fatal("a talk reached the wrong server")
			}
		})
	})

	// Ported: fails closed with bounded probing for a hidden socket and for a
	// suspended server while its process remains alive.
	for _, failure := range []string{"hidden socket", "suspended server"} {
		t.Run(failure, func(t *testing.T) {
			t.Parallel()
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				a, b := w.twoServers()
				b.caller.jsonCommand("name", "Remote")
				b.caller.jsonCommand("role", "set", "Preserve on uncertain evidence.")
				before := w.durableIdentityState()
				id := w.identityIDNamed("Remote")
				marker := w.paneMarker(b.server, b.pane)
				hidden := b.server.Socket + ".unreachable"
				restore := func() {}
				if failure == "hidden socket" {
					if err := os.Rename(b.server.Socket, hidden); err != nil {
						t.Fatal(err)
					}
					restore = func() { _ = os.Rename(hidden, b.server.Socket) }
				} else {
					if err := syscall.Kill(b.pid, syscall.SIGSTOP); err != nil {
						t.Fatal(err)
					}
					restore = func() { _ = syscall.Kill(b.pid, syscall.SIGCONT) }
				}
				func() {
					defer restore()
					if !w.processAlive(int64(b.pid)) {
						t.Fatal("server process ended")
					}
					unknown := offlineRow(id, "Remote", "temporary")
					unknown["presence"] = "unknown"
					requireJSONEqual(t, "list", listedIdentities(t, a.caller), []map[string]any{unknown})
					requireSubset(t, a.caller.jsonCommand("whoami"), map[string]any{"bound": false})
					requireJSONEqual(t, "state", w.durableIdentityState(), before)
					started := time.Now()
					a.caller.preflightError(1, "RECONCILIATION_FAILED", "name", "Remote")
					if elapsed := time.Since(started); elapsed >= 5*time.Second {
						t.Fatalf("probing took %s", elapsed)
					}
					for _, args := range [][]string{{"check", "Remote"}, {"talk", "Remote", "must-not-send-while-unreachable", "--detach"}} {
						result := a.caller.run(append(args, "--json")...)
						doc := w.documentOf(result, nil)
						suggestion, _ := field(doc, "error.suggestion").(string)
						if result.ExitCode != 1 || field(doc, "error.code") != "RECONCILIATION_FAILED" || !strings.Contains(suggestion, b.server.Socket) {
							t.Fatalf("%q: exit %d %v", args, result.ExitCode, doc)
						}
					}
					requireJSONEqual(t, "state", w.durableIdentityState(), before)
					if w.paneMarker(a.server, a.pane) != "" {
						t.Fatal("caller pane marked")
					}
				}()
				if w.paneMarker(b.server, b.pane) != marker {
					t.Fatal("remote marker changed")
				}
				code, doc := w.humanWhoami(b.caller)
				requireJSONEqual(t, "remote whoami", map[string]any{"code": code, "doc": doc}, boundWhoami(id, "Remote", b.pane, "temporary"))
			})
		})
	}

	// Ported: reclaims a proven-dead foreign endpoint without replacing the
	// identity or profile.
	t.Run("dead foreign endpoint", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			a, b := w.twoServers()
			b.caller.jsonCommand("name", "Remote", "-s")
			profile := b.caller.jsonCommand("role", "set", "Survive endpoint death.")
			before := w.durableIdentityState()
			id := w.identityIDNamed("Remote")
			b.server.Run("kill-server")
			waitForPrivateFake(t, t.Context(), func() (bool, error) { return !w.processAlive(int64(b.pid)), nil })
			requireJSONEqual(t, "name", a.caller.jsonCommand("name", "Remote"), map[string]any{"bound": true,
				"session": map[string]any{"unbound": nil}, "id": id, "name": "Remote", "pane": a.pane, "lifetime": "saved"})
			after := w.durableIdentityState()
			requireJSONEqual(t, "identities", after["identities"], before["identities"])
			requireJSONEqual(t, "profiles", after["profiles"], before["profiles"])
			bindings := after["bindings"].([]map[string]any)
			if len(bindings) != 1 || bindings[0]["socket_path"] != a.server.Socket || bindings[0]["id"] == before["bindings"].([]map[string]any)[0]["id"] {
				t.Fatalf("bindings %v", bindings)
			}
			requireJSONEqual(t, "role", a.caller.jsonCommand("role", "show"), profile)
		})
	})

	// Ported: prunes only the restarted socket while retaining another live
	// server and both durable identities.
	t.Run("restarted socket pruned", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			a, b := w.twoServers()
			a.caller.jsonCommand("name", "Local", "-s")
			a.caller.jsonCommand("role", "set", "Survive local restart.")
			b.caller.jsonCommand("name", "Remote")
			before := w.durableIdentityState()
			localID, remoteID := w.identityIDNamed("Local"), w.identityIDNamed("Remote")
			foreign := bindingsOnSocket(before, b.server.Socket)
			if len(foreign) != 1 {
				t.Fatalf("foreign %v", foreign)
			}
			w.restartServer(a.server)
			restarted, _ := w.paneCallerOn(a.server)
			pane := restarted.env["TMUX_PANE"]
			requireJSONEqual(t, "list", listedIdentities(t, restarted), []map[string]any{
				offlineRow(localID, "Local", "saved"), w.liveRow(b.server, "Remote", b.pane)})
			after := w.durableIdentityState()
			requireJSONEqual(t, "bindings", withoutVerification(after["bindings"]), withoutVerification(foreign))
			requireVerifiedNotEarlier(t, foreign, after["bindings"].([]map[string]any))
			requireJSONEqual(t, "identities", after["identities"], before["identities"])
			requireJSONEqual(t, "profiles", after["profiles"], before["profiles"])
			requireJSONEqual(t, "rebind", restarted.jsonCommand("name", "Local"), map[string]any{"bound": true,
				"session": map[string]any{"unbound": nil}, "id": localID, "name": "Local", "pane": pane, "lifetime": "saved"})
			requireJSONEqual(t, "identities after rebind", w.durableIdentityState()["identities"], before["identities"])
			code, doc := w.humanWhoami(b.caller)
			requireJSONEqual(t, "remote whoami", map[string]any{"code": code, "doc": doc}, boundWhoami(remoteID, "Remote", b.pane, "temporary"))
		})
	})

	// Ported: reclaims a dead foreign pane while its original server and
	// another identity remain alive.
	t.Run("dead foreign pane", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			a, b := w.twoServers()
			b.caller.jsonCommand("name", "Remote", "-s")
			profile := b.caller.jsonCommand("role", "set", "Survive pane death.")
			peer := w.mockAgent(b.caller, b.server, nil)
			b.caller.jsonCommand("add", peer.pane, "Survivor")
			before := w.durableIdentityState()
			remoteID, survivorID := w.identityIDNamed("Remote"), w.identityIDNamed("Survivor")
			survivor := bindingsOf(before, survivorID)
			if len(survivor) != 1 {
				t.Fatalf("survivor %v", survivor)
			}
			b.server.Run("kill-pane", "-t", b.pane)
			w.waitPaneGone(b.server, b.pane)
			if !w.processAlive(int64(b.pid)) {
				t.Fatal("server ended with the pane")
			}
			requireJSONEqual(t, "list", listedIdentities(t, a.caller), []map[string]any{
				offlineRow(remoteID, "Remote", "saved"), w.liveRow(b.server, "Survivor", peer.pane)})
			observed := w.durableIdentityState()
			requireJSONEqual(t, "identities", observed["identities"], before["identities"])
			requireJSONEqual(t, "profiles", observed["profiles"], before["profiles"])
			requireJSONEqual(t, "survivor", withoutVerification(bindingsOf(observed, survivorID)), withoutVerification(survivor))
			requireVerifiedNotEarlier(t, survivor, bindingsOf(observed, survivorID))
			requireJSONEqual(t, "name", a.caller.jsonCommand("name", "Remote"), map[string]any{"bound": true,
				"session": map[string]any{"unbound": nil}, "id": remoteID, "name": "Remote", "pane": a.pane, "lifetime": "saved"})
			after := w.durableIdentityState()
			requireJSONEqual(t, "identities after", after["identities"], before["identities"])
			requireJSONEqual(t, "profiles after", after["profiles"], before["profiles"])
			if len(after["bindings"].([]map[string]any)) != 2 {
				t.Fatalf("bindings %v", after["bindings"])
			}
			requireJSONEqual(t, "survivor after", withoutVerification(bindingsOf(after, survivorID)), withoutVerification(survivor))
			requireVerifiedNotEarlier(t, survivor, bindingsOf(after, survivorID))
			requireJSONEqual(t, "role", a.caller.jsonCommand("role", "show"), profile)
			code, doc := w.humanWhoami(b.caller.withPane(peer.pane))
			requireJSONEqual(t, "survivor whoami", map[string]any{"code": code, "doc": doc}, boundWhoami(survivorID, "Survivor", peer.pane, "temporary"))
		})
	})
}
