package cli

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func (w *cliProcessWorld) jsonCommand(args ...string) map[string]any {
	w.t.Helper()
	result := w.run(append(args, "--json")...)
	var doc map[string]any
	if result.ExitCode != 0 || result.Signal != 0 || result.Truncated || len(result.Stderr) != 0 || json.Unmarshal(result.Stdout, &doc) != nil || doc == nil {
		w.t.Fatalf("%q: exit %d stdout %q stderr %q", args, result.ExitCode, result.Stdout, result.Stderr)
	}
	return doc
}

func (w *cliProcessWorld) createIdentity(name string) string {
	w.t.Helper()
	return w.jsonCommand("identity", "create", name)["identity"].(map[string]any)["id"].(string)
}

const uuidNamedIdentity = "11111111-1111-4111-8111-111111111111"

func TestExplicitIdentitySelectionProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		w.calibrateTripwire()
		check := func(value, want string) {
			t.Helper()
			for _, args := range [][]string{{"x", "list", "--identity", value}, {"identity", "show", value}} {
				if got := w.jsonCommand(args...)["identity"].(map[string]any)["id"]; got != want {
					t.Fatalf("%q selected %v, want %s", args, got, want)
				}
			}
		}
		receiver := w.createIdentity("Reviewer")
		check(receiver, receiver)
		check("rEvIeWeR", receiver)
		if w.createIdentity(receiver) == receiver {
			t.Fatal("name collision reused receiver UUID")
		}
		check(receiver, receiver)
		check(uuidNamedIdentity, w.createIdentity(uuidNamedIdentity))
		retired := w.createIdentity("Retired")
		w.jsonCommand("rm", "Retired", "--force")
		for _, value := range []string{retired, "22222222-2222-4222-8222-222222222222"} {
			w.preflightError(3, "NAME_NOT_FOUND", "x", "list", "--identity", value)
			w.preflightError(3, "NAME_NOT_FOUND", "identity", "show", value)
		}
		w.preflightError(1, "INVALID_NAME", "identity", "show", "   ")
	})
}

func TestIncomingIdentitySelectionProcess(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		w.calibrateTripwire()
		w.createIdentity("Sender")
		receiver := w.createIdentity("Receiver")
		foreign := w.createIdentity("Foreign")
		collision := w.createIdentity(receiver)
		if collision == receiver {
			t.Fatal("name collision reused receiver UUID")
		}
		deliver := func(name, selector, id, message string) string {
			t.Helper()
			request := w.jsonCommand("talk", name, message, "--identity", "Sender", "--detach")["requestId"].(string)
			detail := w.jsonCommand("x", "show", request, "--incoming", "--identity", selector)
			exchange := detail["exchange"].(map[string]any)
			if detail["identity"].(map[string]any)["id"] != id || exchange["requestId"] != request || exchange["prompt"].(map[string]any)["message"] != message {
				t.Fatalf("wrong incoming exchange for %s: %v", selector, detail)
			}
			return request
		}
		request := deliver("Receiver", receiver, receiver, "Only the recipient may read this.")
		denied := func(id string) {
			t.Helper()
			w.preflightError(3, "X_NOT_FOUND", "x", "show", request, "--incoming", "--identity", id)
		}
		denied(foreign)
		denied(collision)
		deliver(uuidNamedIdentity, uuidNamedIdentity, w.createIdentity(uuidNamedIdentity), "Fallback name owns only this request.")
		denied(uuidNamedIdentity)
		w.requireNoTmux()
		w.preflightError(1, "IDENTITY_REQUIRED", "x", "list")
	})
}

// The caller shares the offline process's private store. Only the caller
// has a pane claim and access to tmux, as in the Docker fixture.
func (w *cliProcessWorld) paneCaller() (*cliProcessWorld, *tmuxtest.Server) {
	w.t.Helper()
	server := tmuxtest.Start(w.t)
	server.Run("set-option", "-gw", "pane-border-status", "top")
	caller := *w
	caller.env = maps.Clone(w.env)
	caller.env["PATH"] = clitest.ToolPath
	caller.env["TMUX"] = server.Socket + "," + strings.TrimSpace(server.Run("display-message", "-p", "#{pid}")) + ",0"
	caller.env["TMUX_PANE"] = strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
	return &caller, server
}

func TestVerifiedStatusPromotionProcess(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		caller, _ := w.paneCaller()
		id := caller.jsonCommand("name", "Contractor")["id"].(string)
		set := caller.jsonCommand("identity", "status", "set", "Reviewing", "--mood", "focused", "--for", "60m")
		status := set["status"].(map[string]any)
		if set["identityId"] != id || status["activity"] != "Reviewing" || status["mood"] != "focused" || status["stale"] != false {
			t.Fatalf("set: %v", set)
		}
		for _, step := range []struct{ command, lifetime string }{{"show", "temporary"}, {"create", "saved"}} {
			identity := caller.jsonCommand("identity", step.command, "Contractor")["identity"].(map[string]any)
			if identity["id"] != id || identity["lifetime"] != step.lifetime {
				t.Fatalf("%s: %v", step.command, identity)
			}
		}
		outside := *caller
		outside.env = maps.Clone(caller.env)
		delete(outside.env, "TMUX")
		delete(outside.env, "TMUX_PANE")
		requireJSONEqual(t, "status after promotion", outside.jsonCommand("identity", "status", "show", "--identity", "Contractor"), set)
		caller.jsonCommand("identity", "status", "clear")
		if got, ok := caller.jsonCommand("identity", "status", "show")["status"]; !ok || got != nil {
			t.Fatalf("cleared status: %v (present %t)", got, ok)
		}
	})
}

func TestVerifiedSavedNotebookProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		caller, _ := w.paneCaller()
		id := caller.jsonCommand("name", "Saved Researcher", "-s")["id"].(string)
		path := filepath.Join(w.root, "notes", id, "notes.md")
		check := func(doc map[string]any, created bool) {
			t.Helper()
			if doc["identityId"] != id || doc["path"] != path || doc["created"] != created {
				t.Fatalf("notes for %s: %v", id, doc)
			}
		}
		check(caller.jsonCommand("notes", "path"), true)
		const content = "# durable local context\n"
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		check(w.jsonCommand("notes", "path", "--identity", "Saved Researcher"), false)
		if data, err := os.ReadFile(path); err != nil || string(data) != content {
			t.Fatalf("notes %q: %v", data, err)
		}
	})
}

func TestUnverifiedNotebookProcess(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		caller, server := w.paneCaller()
		id := caller.jsonCommand("name", "Temporary")["id"].(string)
		caller.preflightError(1, "NOTES_SAVED_IDENTITY_REQUIRED", "notes", "path")
		notes := filepath.Join(w.root, "notes")
		if _, err := os.Lstat(filepath.Join(notes, id)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("temporary notebook: %v", err)
		}
		caller.changeBindingID(server, "different-binding")
		caller.preflightError(1, "IDENTITY_REQUIRED", "notes", "path")
		if _, err := os.Lstat(notes); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("unverified notebook: %v", err)
		}
	})
}

func (w *cliProcessWorld) agentOption() string {
	if w.binary == "tmt" {
		return "@tmt.agent"
	}
	return tmux.AgentOption
}

func (w *cliProcessWorld) paneMarker(server *tmuxtest.Server, pane string) string {
	return server.Run("show-options", "-pqv", "-t", pane, w.agentOption())
}

func (w *cliProcessWorld) changeBindingID(server *tmuxtest.Server, id string) map[string]any {
	w.t.Helper()
	pane := w.env["TMUX_PANE"]
	metadata := jsonValue(w.t, []byte(w.paneMarker(server, pane))).(map[string]any)
	metadata["globalIdentity"].(map[string]any)["bindingId"] = id
	data, err := json.Marshal(metadata)
	if err != nil {
		w.t.Fatal(err)
	}
	server.Run("set-option", "-p", "-t", pane, w.agentOption(), string(data))
	return metadata
}
