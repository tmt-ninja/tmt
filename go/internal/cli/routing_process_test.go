package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

var unknownActivity = map[string]any{"state": "unknown", "sinceMs": nil, "lastActivityMs": nil, "providers": map[string]any{}}

// workspaceDir is a new directory under the sandbox, resolved as a pane
// reports its cwd.
func (w *cliProcessWorld) workspaceDir(name string) (dir, resolved string) {
	w.t.Helper()
	dir = filepath.Join(w.sandbox, name)
	if err := os.Mkdir(dir, 0o700); err != nil {
		w.t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		w.t.Fatal(err)
	}
	return dir, resolved
}

func paneCommand(server *tmuxtest.Server, pane string) string {
	return strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{pane_current_command}"))
}

// Ported: global identity and runtime routing (routing.e2e).
func TestRoutingProcess(t *testing.T) {
	t.Parallel()
	// Ported: routes names, an ordinary all identity, and direct pane
	// targets across workspaces.
	t.Run("names, all and direct targets across workspaces", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, base := w.agentWorld(nil)
			server := self.server
			alphaDir, alphaCwd := w.workspaceDir("alpha-workspace")
			allDir, allCwd := w.workspaceDir("all-workspace")
			callerDir, _ := w.workspaceDir("caller-workspace")
			alpha := w.mockAgentIn(alphaDir, base, server, nil)
			all := w.mockAgentIn(allDir, base, server, nil)
			bind := func(dir, pane, name string) string {
				t.Helper()
				_, doc := caller.in(dir, "add", pane, name)
				id, _ := doc["id"].(string)
				requireJSONEqual(t, "add "+name, doc, map[string]any{"bound": true, "session": map[string]any{"unbound": nil},
					"id": id, "name": name, "pane": pane, "lifetime": "temporary"})
				metadata := jsonValue(t, []byte(w.paneMarker(server, pane))).(map[string]any)
				requireSubset(t, metadata, map[string]any{"globalIdentity.name": name, "globalIdentity.canonicalName": strings.ToLower(name)})
				return id
			}
			alphaID := bind(alphaDir, alpha.pane, "Alpha")
			allID := bind(allDir, all.pane, "all")
			row := func(id, name string, agent *mockAgent, cwd string) map[string]any {
				return map[string]any{"id": id, "name": name, "canonicalName": strings.ToLower(name), "lifetime": "temporary",
					"presence": "active", "pane": agent.pane, "target": paneTarget(server, agent.pane), "cwd": cwd,
					"command": paneCommand(server, agent.pane),
					"session": map[string]any{"activity": unknownActivity, "unbound": nil, "learning": nil, "startRefusal": nil}}
			}
			inCaller := *caller
			inCaller.sandbox = callerDir
			requireJSONEqual(t, "list", listedIdentities(t, &inCaller), []map[string]any{row(allID, "all", all, allCwd), row(alphaID, "Alpha", alpha, alphaCwd)})

			const normalized, alphaMessage = " ＡＬＰＨＡ ", "route to normalized alpha"
			_, talk := caller.in(callerDir, "talk", normalized, alphaMessage, "--timeout", "8")
			requireSubset(t, talk, map[string]any{"target": normalized, "pane": alpha.pane, "status": "completed",
				"identity": map[string]any{"name": "Alpha", "canonicalName": "alpha"}})
			if !strings.Contains(talk["response"].(string), "mock-agent response: "+alphaMessage) {
				t.Fatalf("alpha talk %v", talk)
			}
			alpha.waitEvent("submitted", talk["requestId"].(string))
			const allMessage = "route only to identity named all"
			_, talk = caller.in(callerDir, "talk", "all", allMessage, "--timeout", "8")
			requireSubset(t, talk, map[string]any{"target": "all", "pane": all.pane, "status": "completed",
				"identity": map[string]any{"name": "all", "canonicalName": "all"}})
			all.waitEvent("submitted", talk["requestId"].(string))
			if alpha.inputLines(allMessage) != 0 || all.inputLines(alphaMessage) != 0 {
				t.Fatal("a named talk reached the other pane")
			}
			direct := paneTarget(server, self.pane)
			const directMessage = "route directly to unnamed pane"
			_, talk = caller.in(callerDir, "talk", direct, directMessage, "--timeout", "8")
			if _, has := talk["identity"]; has || talk["target"] != direct || talk["pane"] != self.pane || talk["status"] != "completed" {
				t.Fatalf("direct talk %v", talk)
			}
			self.waitEvent("submitted", talk["requestId"].(string))
			waitPaneText(t, server, alpha.pane, "mock-agent summary: "+alphaMessage)
			_, checked := caller.in(callerDir, "check", normalized, "25")
			requireSubset(t, checked, map[string]any{"target": normalized, "pane": alpha.pane, "lines": float64(25),
				"identity": map[string]any{"name": "Alpha", "canonicalName": "alpha"}})
			if !strings.Contains(checked["output"].(string), "mock-agent summary: "+alphaMessage) {
				t.Fatalf("check output %q", checked["output"])
			}
			_, focused := caller.in(callerDir, "list", direct)
			selfCwd, err := filepath.EvalSymlinks(w.sandbox)
			if err != nil {
				t.Fatal(err)
			}
			if focused["target"] != direct || focused["identity"] != nil {
				t.Fatalf("focused %v", focused)
			}
			requireSubset(t, focused["pane"].(map[string]any), map[string]any{"id": self.pane, "target": direct, "cwd": selfCwd,
				"command": paneCommand(server, self.pane)})
		})
	})

	// Ported: rejects stale, unknown, legacy-order, and team-scoped inputs
	// without side effects.
	t.Run("rejected inputs", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, base := w.agentWorld(nil)
			alpha := w.mockAgent(base, self.server, nil)
			caller.jsonCommand("add", alpha.pane, "Alpha")
			metadata := w.paneMarker(self.server, alpha.pane)
			exact := func(label string, status int, want map[string]any, args ...string) map[string]any {
				t.Helper()
				result := caller.run(append(args, "--json")...)
				doc := w.documentOf(result, nil)
				if result.ExitCode != status || len(result.Stderr) != 0 {
					t.Fatalf("%s exit %d %v", label, result.ExitCode, doc)
				}
				if want != nil {
					requireJSONEqual(t, label, doc, want)
				}
				return doc
			}
			exact("unknown", 3, map[string]any{"error": map[string]any{"code": "NAME_NOT_FOUND", "message": "Identity 'all' was not found."}},
				"talk", "all", "must not broadcast")
			exact("stale", 3, map[string]any{"error": map[string]any{"code": "PANE_NOT_FOUND", "message": "Pane target '%99999' was not found."}},
				"check", "%99999")
			legacy := exact("legacy order", 1, nil, "add", "legacy-name", alpha.pane)
			if field(legacy, "error.code") != "LEGACY_ADD_ORDER" ||
				!strings.Contains(field(legacy, "error.message").(string), "The v4 add argument order is no longer supported.") ||
				!strings.Contains(field(legacy, "error.suggestion").(string), w.binary+" add "+alpha.pane+" legacy-name") {
				t.Fatalf("legacy order %v", legacy)
			}
			team := map[string]any{"error": map[string]any{"code": "UNSUPPORTED_TEAM", "message": "Team workflows are not supported."}}
			exact("team command", 1, team, "team", "list")
			result := caller.run("--team", "legacy", "talk", "Alpha", "must not send", "--json")
			if result.ExitCode != 1 || len(result.Stderr) != 0 {
				t.Fatalf("team flag %+v %q", result, result.Stderr)
			}
			requireJSONEqual(t, "team flag", w.documentOf(result, nil), team)
			for _, agent := range []*mockAgent{self, alpha} {
				if agent.has("request", "") {
					t.Fatalf("delivered: %q", agent.events())
				}
			}
			if w.paneMarker(self.server, alpha.pane) != metadata {
				t.Fatal("metadata changed")
			}
		})
	})

	// Ported: returns a stable empty identity list.
	t.Run("empty identity list", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, _, _ := w.agentWorld(nil)
			if got := caller.jsonCommand("list"); !reflect.DeepEqual(got, map[string]any{"identities": []any{}}) {
				t.Fatalf("list %v", got)
			}
		})
	})
}
