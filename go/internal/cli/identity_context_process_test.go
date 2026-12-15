package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
)

// Ported: read-only identity context through verified callers.
func TestIdentityContextProcess(t *testing.T) {
	t.Parallel()
	// Ported: distinguishes a verified empty pane from invalid caller evidence without mutations.
	t.Run("empty pane and invalid caller", func(t *testing.T) {
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, server := w.paneCaller()
			caller.jsonCommand("name", "Former Reader", "-s")
			caller.jsonCommand("unbind")
			pane := caller.env["TMUX_PANE"]
			metadata := func() string { return server.Run("show-options", "-p", "-q", "-t", pane, "-v", tmux.AgentOption) }
			before, beforeMetadata := w.durableIdentityState(), metadata()
			human := caller.run("whoami", "--context")
			if want := "TMT: this pane has no identity. If the user wants TMT messaging here, they can run: " + filepath.Base(w.executable) + " name <name> (-s to save).\n"; human.ExitCode != 0 ||
				len(human.Stderr) != 0 || string(human.Stdout) != want {
				t.Fatalf("human context %+v, want %q", human, want)
			}
			requireSubset(t, caller.jsonCommand("whoami", "--context"), map[string]any{"bound": false, "status": "unbound"})
			invalid := *caller
			invalid.env = map[string]string{}
			for key, value := range caller.env {
				invalid.env[key] = value
			}
			invalid.env["TMUX_PANE"] = "invalid"
			requireSubset(t, invalid.jsonCommand("whoami", "--context"), map[string]any{"bound": false, "status": "unavailable"})
			if !reflect.DeepEqual(w.durableIdentityState(), before) || metadata() != beforeMetadata {
				t.Fatal("context reads changed identity state or pane metadata")
			}
		})
	})
	// Ported: observes a temporary/saved binding without renewing or creating state.
	for _, saved := range []bool{false, true} {
		name := map[bool]string{false: "temporary", true: "saved"}[saved]
		t.Run(name+" binding", func(t *testing.T) {
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				caller, _ := w.paneCaller()
				args := []string{"name", "Context Reader"}
				if saved {
					args = append(args, "-s")
				}
				id := caller.jsonCommand(args...)["id"].(string)
				caller.jsonCommand("role", "set", "Review implementation and tests.")
				before := w.durableIdentityState()
				notes := filepath.Join(w.root, "notes")
				if _, err := os.Stat(notes); !os.IsNotExist(err) {
					t.Fatalf("notes before context: %v", err)
				}
				program := filepath.Base(w.executable)
				result := caller.run("whoami", "--context", "--json")
				if result.ExitCode != 0 || len(result.Stdout) > 4096 {
					t.Fatalf("context %+v", result)
				}
				context := jsonObject(t, string(result.Stdout))
				requireSubset(t, context, map[string]any{"bound": true, "id": id, "name": "Context Reader", "lifetime": name,
					"role": "Review implementation and tests.", "notesPath": nil, "extensions": []any{},
					"originated": map[string]any{"count": 0.0, "inspect": program + " x --identity '" + id + "' --json"},
					"incoming":   map[string]any{"count": 0.0, "inspect": program + " inbox --identity '" + id + "' --json"}})
				human := caller.run("whoami", "--context")
				if text := string(human.Stdout); human.ExitCode != 0 || !strings.Contains(text, id) ||
					!strings.Contains(text, `Role: "Review implementation and tests."`) || len(text) > 4096 {
					t.Fatalf("human context %+v", human)
				}
				// Retain last_verified_at: context must not reconcile or renew the binding.
				if !reflect.DeepEqual(w.durableIdentityState(), before) {
					t.Fatal("context changed identity state")
				}
				if _, err := os.Stat(notes); !os.IsNotExist(err) {
					t.Fatalf("context created notes: %v", err)
				}
			})
		})
	}
	// Ported: returns an existing saved notebook path without reading or rewriting its content.
	t.Run("existing notebook", func(t *testing.T) {
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, _ := w.paneCaller()
			caller.jsonCommand("name", "Notebook Reader", "-s")
			path := caller.jsonCommand("notes", "path")["path"].(string)
			const content = "Private notebook content must not be injected.\n"
			writeFixture(t, path, content)
			before := w.durableIdentityState()
			stat, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			result := caller.run("whoami", "--context", "--json")
			requireSubset(t, jsonObject(t, string(result.Stdout)), map[string]any{"bound": true, "notesPath": path})
			if strings.Contains(string(result.Stdout), strings.TrimSpace(content)) {
				t.Fatal("context injected the notebook")
			}
			after, err := os.Stat(path)
			if err != nil || string(mustRead(t, path)) != content || !after.ModTime().Equal(stat.ModTime()) {
				t.Fatalf("notebook changed: %v", err)
			}
			if !reflect.DeepEqual(w.durableIdentityState(), before) {
				t.Fatal("context changed identity state")
			}
		})
	})
}
