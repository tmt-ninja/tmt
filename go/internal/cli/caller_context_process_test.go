//go:build darwin || linux

package cli

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// detachedRun runs the CLI with exactly env as an orphan: the shell that
// starts it exits at once, so its parent chain ends at init and its
// caller-kind evidence is env alone, never the test runner's ancestry.
func (w *cliProcessWorld) detachedRun(env map[string]string, args ...string) (int, map[string]any, string) {
	w.t.Helper()
	dir := w.t.TempDir()
	argv := []string{"-c", `d=$1; shift
( "$@" > "$d/stdout" 2> "$d/stderr"; printf '%s' "$?" > "$d/exit.tmp"; mv "$d/exit.tmp" "$d/exit" ) < /dev/null > /dev/null 2>&1 &`,
		"detached", dir, "/usr/bin/env", "-i"}
	for _, key := range slices.Sorted(maps.Keys(env)) {
		argv = append(argv, key+"="+env[key])
	}
	argv = append(append(argv, w.executable), args...)
	var launcher []string
	for _, key := range slices.Sorted(maps.Keys(w.env)) {
		launcher = append(launcher, key+"="+w.env[key])
	}
	if _, err := clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: "/bin/sh", Args: argv, Dir: w.sandbox,
		Env: launcher, Timeout: 10 * time.Second, MaxOut: 1 << 10}); err != nil {
		w.t.Fatal(err)
	}
	waitForPrivateFake(w.t, w.t.Context(), func() (bool, error) {
		_, err := os.Stat(filepath.Join(dir, "exit"))
		return err == nil, nil
	})
	read := func(name string) string { return string(mustRead(w.t, filepath.Join(dir, name))) }
	code, err := strconv.Atoi(read("exit"))
	if err != nil {
		w.t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(read("stdout")), &doc); err != nil {
		w.t.Fatalf("%q stdout %q: %v", args, read("stdout"), err)
	}
	return code, doc, read("stderr")
}

// humanWhoami runs whoami --json for caller, detached and without the
// world's agent mark (the e2e caller had none). The Go CLI must report a
// human caller; the native oracle predates callerKind (#7421).
func (w *cliProcessWorld) humanWhoami(caller *cliProcessWorld) (int, map[string]any) {
	w.t.Helper()
	env := maps.Clone(caller.env)
	delete(env, "TMT_AGENT")
	code, doc, stderr := w.detachedRun(env, "whoami", "--json")
	kind, has := doc["callerKind"]
	if stderr != "" || (has && kind != "human") || (!has && !strings.HasSuffix(w.t.Name(), "/native")) {
		w.t.Fatalf("whoami exit %d %v %q", code, doc, stderr)
	}
	delete(doc, "callerKind")
	return code, doc
}

func (w *cliProcessWorld) withPane(pane string) *cliProcessWorld {
	out := *w
	out.env = maps.Clone(w.env)
	out.env["TMUX_PANE"] = pane
	return &out
}

func panePID(t *testing.T, server interface{ Run(...string) string }, pane string) float64 {
	t.Helper()
	pid, err := strconv.Atoi(strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{pane_pid}")))
	if err != nil {
		t.Fatal(err)
	}
	return float64(pid)
}

const paneNotFoundMessage = "Not running inside a resolvable tmux pane."

// requireNoPane: a caller that names no host at all is told how to start a
// member (#9080). One with stale or foreign evidence is not.
func (w *cliProcessWorld) requireNoPane(caller *cliProcessWorld, args ...string) {
	w.t.Helper()
	_, socket := caller.env["TMUX"]
	_, pane := caller.env["TMUX_PANE"]
	if !socket && !pane && args[0] == "whoami" {
		w.requireExactError(caller, 3, "PANE_NOT_FOUND", "This terminal belongs to no member.", args...)
		return
	}
	if !socket && !pane && args[0] == "unbind" {
		w.requireExactError(caller, 3, "PANE_NOT_FOUND", "This terminal belongs to no member. Nothing was unbound.", args...)
		return
	}
	if socket || pane || args[0] != "name" && args[0] != "this" {
		w.requireExactError(caller, 3, "PANE_NOT_FOUND", paneNotFoundMessage, args...)
		return
	}
	result := caller.run(append(args, "--json")...)
	requireJSONEqual(w.t, strings.Join(args, " "), map[string]any{"exit": result.ExitCode, "doc": w.documentOf(result, nil)},
		map[string]any{"exit": 3, "doc": map[string]any{"error": map[string]any{"code": "PANE_NOT_FOUND",
			"message":    "This terminal belongs to no member, so there is nothing to name here.",
			"suggestion": "Start an agent in a terminal of its own with: " + flavor.Binary + " run -- " + args[1] + " claude"}}})
}

const identityRequiredMessage = "An identity is required; use --identity or run from a verified bound pane."

// requireExactError checks an error document (whoami's through humanWhoami).
func (w *cliProcessWorld) requireExactError(caller *cliProcessWorld, status int, code, message string, args ...string) {
	w.t.Helper()
	var exit int
	var doc map[string]any
	if args[0] == "whoami" {
		exit, doc = w.humanWhoami(caller)
	} else {
		result := caller.run(append(args, "--json")...)
		if len(result.Stderr) != 0 {
			w.t.Fatalf("%q stderr %q", args, result.Stderr)
		}
		exit, doc = result.ExitCode, w.documentOf(result, nil)
	}
	if exit != status {
		w.t.Fatalf("%q exit %d %v", args, exit, doc)
	}
	requireJSONEqual(w.t, strings.Join(args, " "), doc, map[string]any{"error": map[string]any{"code": code, "message": message}})
}

// Ported: strict caller context (caller-context.e2e).
func TestCallerContextProcess(t *testing.T) {
	t.Parallel()
	// Ported: discovers the originating pane from a real tmux child process
	// with missing TMUX_PANE, and with missing TMUX and TMUX_PANE.
	for _, strip := range []string{"pane", "both"} {
		t.Run("real child without "+strip, func(t *testing.T) {
			t.Parallel()
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				base, server := w.defaultCatCaller()
				real := w.realCLIPane(base, server, "t", map[string]string{"REAL_CLI_STRIP": strip}, "--json", "name", "RealCaller")
				peer := w.mockAgent(base, server, nil)
				server.Run("select-pane", "-t", peer.pane)
				code, doc, stderr := real.run()
				if code != 0 || stderr != "" {
					t.Fatalf("exit %d %v %q", code, doc, stderr)
				}
				requireJSONEqual(t, "name", doc, map[string]any{"bound": true, "session": map[string]any{"unbound": nil},
					"id": w.identityIDNamed("RealCaller"), "name": "RealCaller", "pane": real.pane, "lifetime": "temporary"})
				pid := panePID(t, server, real.pane)
				bindings := w.rows("SELECT pane_id, pane_pid FROM bindings")
				if len(bindings) != 1 || bindings[0]["pane_id"] != real.pane || float64(bindings[0]["pane_pid"].(int64)) != pid {
					t.Fatalf("bindings %v (pane pid %v)", bindings, pid)
				}
				var marker map[string]any
				if err := json.Unmarshal([]byte(w.paneMarker(server, real.pane)), &marker); err != nil || field(marker, "globalIdentity.panePid") != pid {
					t.Fatalf("marker %v: %v", marker, err)
				}
				if w.paneMarker(server, peer.pane) != "" || !w.processAlive(int64(pid)) {
					t.Fatal("peer was marked or the caller pane ended")
				}
			})
		})
	}

	// Ported: resolves the this alias from the real pane ancestry with both
	// variables missing.
	t.Run("this alias from ancestry", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			base, server := w.defaultCatCaller()
			real := w.realCLIPane(base, server, "t", map[string]string{"REAL_CLI_STRIP": "both"}, "--json", "this", "AliasCaller")
			peer := w.mockAgent(base, server, nil)
			server.Run("select-pane", "-t", peer.pane)
			code, doc, stderr := real.run()
			if code != 0 || stderr != "" {
				t.Fatalf("exit %d %v %q", code, doc, stderr)
			}
			requireJSONEqual(t, "this", doc, map[string]any{"bound": true, "session": map[string]any{"unbound": nil},
				"id": w.identityIDNamed("AliasCaller"), "name": "AliasCaller", "pane": real.pane, "lifetime": "temporary"})
			if w.paneMarker(server, peer.pane) != "" {
				t.Fatal("peer was marked")
			}
		})
	})

	// Ported: does not report a stripped descendant as outside tmux in human
	// output.
	t.Run("stripped descendant human output", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			base, server := w.defaultCatCaller()
			real := w.realCLIPane(base, server, "t", map[string]string{"REAL_CLI_STRIP": "both"}, "whoami")
			base.outside().jsonCommand("add", real.pane, "HumanCaller")
			code, stdout, stderr := real.runText()
			if code != 0 || stderr != "" || stdout != "HumanCaller (temporary) on pane "+real.pane+"\n" {
				t.Fatalf("exit %d %q %q", code, stdout, stderr)
			}
		})
	})

	// Ported: uses real socket and selected-pane evidence for every implicit
	// identity and role operation.
	t.Run("implicit identity and role operations", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			base, server := w.defaultCatCaller()
			pane := base.env["TMUX_PANE"]
			base.jsonCommand("name", "Current")
			base.jsonCommand("role", "set", "initial caller profile")
			whoami := func(caller *cliProcessWorld, name, pane string) {
				t.Helper()
				code, doc := w.humanWhoami(caller)
				requireJSONEqual(t, "whoami "+name, map[string]any{"code": code, "doc": doc}, map[string]any{"code": 0, "doc": map[string]any{
					"interfaceKind": "container", "sessionState": "unknown", "bound": true, "session": map[string]any{"unbound": nil},
					"id": w.identityIDNamed(name), "name": name, "pane": pane, "lifetime": "temporary"}})
			}
			whoami(base, "Current", pane)
			requireSubset(t, base.jsonCommand("role", "show"), map[string]any{"identity.name": "Current", "role.content": "initial caller profile"})
			base.jsonCommand("role", "set", "updated caller profile")
			base.jsonCommand("role", "clear")
			if role, has := base.jsonCommand("role", "show")["role"]; !has || role != nil {
				t.Fatalf("cleared role %v", role)
			}
			base.jsonCommand("name", "Current")
			base.jsonCommand("this", "Current")
			peer := w.mockAgent(base, server, nil)
			base.jsonCommand("add", peer.pane, "Peer")
			whoami(base.withPane(peer.pane), "Peer", peer.pane)
			if got := field(base.withPane(peer.pane).jsonCommand("role", "show"), "identity.name"); got != "Peer" {
				t.Fatalf("peer role identity %v", got)
			}
			base.jsonCommand("unbind")
			code, doc := w.humanWhoami(base)
			requireJSONEqual(t, "unbound whoami", map[string]any{"code": code, "doc": doc}, map[string]any{"code": 0, "doc": map[string]any{
				"bound": false, "pane": pane, "interfaceKind": "container", "sessionState": "unknown"}})
		})
	})

	// Ported: rejects stale, aliased, and foreign caller evidence without
	// durable or presentation mutation.
	t.Run("invalid caller evidence", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			base, server := w.defaultCatCaller()
			pane := base.env["TMUX_PANE"]
			base.jsonCommand("name", "Stable")
			base.jsonCommand("role", "set", "must survive invalid callers")
			before, marker, title := w.durableIdentityState(), w.paneMarker(server, pane), paneTitle(server, pane)
			socket, rest, _ := strings.Cut(base.env["TMUX"], ",")
			pid, session, _ := strings.Cut(rest, ",")
			serverPID, err := strconv.Atoi(pid)
			if err != nil {
				t.Fatal(err)
			}
			for label, env := range map[string]map[string]string{
				"missing caller context": {"TMUX": "", "TMUX_PANE": ""},
				"stale pane":             {"TMUX_PANE": "%99999"},
				"pane alias":             {"TMUX_PANE": paneTarget(server, pane)},
				"foreign socket":         {"TMUX": socket + "-foreign," + pid + "," + session},
				"foreign server pid":     {"TMUX": socket + "," + strconv.Itoa(serverPID+1) + "," + session},
			} {
				caller := *base
				caller.env = maps.Clone(base.env)
				for key, value := range env {
					if value == "" {
						delete(caller.env, key)
					} else {
						caller.env[key] = value
					}
				}
				for _, args := range [][]string{{"name", "Replacement"}, {"this", "Replacement"}, {"whoami"}, {"unbind"},
					{"role", "show"}, {"role", "set", "should not write"}, {"role", "clear"}} {
					if args[0] == "role" {
						w.requireExactError(&caller, 1, "IDENTITY_REQUIRED", identityRequiredMessage, args...)
					} else {
						w.requireNoPane(&caller, args...)
					}
					requireJSONEqual(t, label+": "+strings.Join(args, " "), w.durableIdentityState(), before)
					if w.paneMarker(server, pane) != marker || paneTitle(server, pane) != title {
						t.Fatalf("%s: %q changed the pane", label, args)
					}
				}
			}
		})
	})

	// Ported: rejects an outside implicit caller before bootstrapping fresh
	// storage.
	t.Run("outside caller before storage", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, server := w.defaultPaneCaller()
			pane := caller.env["TMUX_PANE"]
			title := paneTitle(server, pane)
			for label, invalid := range map[string]*cliProcessWorld{"missing caller": caller.outside(), "stale caller": caller.withPane("%99999")} {
				for _, args := range [][]string{{"whoami"}, {"name", "MustNotBind"}, {"this", "MustNotBind"}, {"unbind"},
					{"role", "show"}, {"role", "set", "must not write"}, {"role", "clear"}} {
					if args[0] == "role" {
						w.requireExactError(invalid, 1, "IDENTITY_REQUIRED", identityRequiredMessage, args...)
					} else {
						w.requireNoPane(invalid, args...)
					}
					w.requireNoDatabase()
					if w.paneMarker(server, pane) != "" || paneTitle(server, pane) != title {
						t.Fatalf("%s: %q changed the pane", label, args)
					}
				}
			}
		})
	})

	// Ported: allows explicit targets and offline explicit roles without
	// caller context.
	t.Run("explicit targets without caller context", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			base, server := w.defaultCatCaller()
			outside := base.outside()
			peer := w.mockAgent(base, server, nil)
			requireJSONEqual(t, "add", outside.jsonCommand("add", peer.pane, "Peer"), map[string]any{"bound": true,
				"session": map[string]any{"unbound": nil}, "id": w.identityIDNamed("Peer"), "name": "Peer", "pane": peer.pane, "lifetime": "temporary"})
			const message = "explicit outside caller"
			talk := outside.jsonCommand("talk", "Peer", message, "--timeout", "5")
			id, _ := talk["requestId"].(string)
			if !strings.Contains(talk["response"].(string), "mock-agent response: "+message) {
				t.Fatalf("talk %v", talk)
			}
			peer.waitEvent("submitted", id)
			if output := outside.jsonCommand("check", "Peer", "20")["output"].(string); !strings.Contains(output, "mock-agent summary: "+message) {
				t.Fatalf("check %q", output)
			}
			w.jsonCommand("role", "set", "offline explicit profile", "--identity", "Peer")
			if got := field(w.jsonCommand("role", "show", "--identity", "Peer"), "role.content"); got != "offline explicit profile" {
				t.Fatalf("offline role %v", got)
			}
			w.jsonCommand("role", "clear", "--identity", "Peer")
			if role, has := w.jsonCommand("role", "show", "--identity", "Peer")["role"]; !has || role != nil {
				t.Fatalf("cleared role %v", role)
			}
			w.requireNoTmux()
		})
	})
}
