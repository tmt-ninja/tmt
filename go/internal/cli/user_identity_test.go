package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// personApplication is the CLI as a person's shell starts it.
func personApplication() application {
	app := systemApplication()
	app.caller.lookup, app.caller.ancestry = callerKindLookup(nil), callerKindPS(callerShellChain, nil, nil)
	return app
}

// user.name and the user mark together decide who counts as the user, so an
// agent changes neither: not by a command, not by renaming the user's identity,
// not through the local API that the board uses.
func TestOnlyTheUserDecidesWhoTheUserIs(t *testing.T) {
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	for key, value := range map[string]string{"HOME": t.TempDir(), "XDG_CONFIG_HOME": t.TempDir(), flavor.EnvHome: root.Dir, "TMUX": "", "TMUX_PANE": ""} {
		t.Setenv(key, value)
	}
	t.Chdir(t.TempDir())
	person := personApplication()
	agent, provider, unknown := person, person, person
	agent.caller.lookup = callerKindLookup(map[string]string{"TMT_AGENT": ""})
	provider.caller.ancestry = callerKindPS(callerProviderChain, nil, nil)
	unknown.caller.ancestry = callerKindPS("", fmt.Errorf("no process table"), nil)

	run := func(app application, input string, status int, args ...string) map[string]any {
		t.Helper()
		path := filepath.Join(t.TempDir(), "stdin")
		if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
			t.Fatal(err)
		}
		stdin, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer stdin.Close()
		app.stdin = stdin
		if args[0] != "api" {
			args = append(args, "--json")
		}
		var stdout, stderr bytes.Buffer
		var document map[string]any
		if got := app.run(t.Context(), args, &stdout, &stderr); got != status || json.Unmarshal(stdout.Bytes(), &document) != nil {
			t.Fatalf("%v: exit %d, want %d\n%s%s", args, got, status, &stdout, &stderr)
		}
		return document
	}
	id := func(name string) string {
		return run(person, "", 0, "identity", "create", name)["identity"].(map[string]any)["id"].(string)
	}
	api := func(operation string, input map[string]any) string {
		body, err := json.Marshal(map[string]any{"version": 1, "operation": operation, "input": input})
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	ada, worker := id("Ada"), id("Worker")
	change := func(key string) []map[string]any {
		return []map[string]any{{"key": key, "expect": "any", "then": map[string]any{"set": "true"}}}
	}
	marks := func(identity string) string {
		return api("identity.meta.apply", map[string]any{"identityId": identity, "changes": change("user")})
	}
	renames := func(identity, from, to string) string {
		return api("identity.rename", map[string]any{"identityId": identity, "expectedName": from, "name": to})
	}
	apply, err := json.Marshal(change("user"))
	if err != nil {
		t.Fatal(err)
	}

	// The person, by command and by the API.
	run(person, "", 0, "config", "set", "user.name", "Ada", "--global")
	run(person, marks(ada), 0, "api")
	for _, value := range []string{"", "%1", strings.Repeat("a", 65)} {
		run(person, "", 1, "config", "set", "user.name", value, "--global")
	}
	run(person, "", 1, "config", "set", "user.name", "Ada")

	state := func() string {
		config, err := os.ReadFile(root.Config)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := json.Marshal(storagetest.EveryTable(t, t.Context(), root.Database))
		if err != nil {
			t.Fatal(err)
		}
		return string(config) + string(rows)
	}
	before := state()
	for caller, app := range map[string]application{"agent": agent, "provider": provider, "unknown": unknown} {
		for _, tc := range []struct {
			args    []string
			input   string
			command string
		}{
			{[]string{"config", "set", "user.name", "Worker", "--global"}, "", "config set user.name NAME --global"},
			{[]string{"identity", "meta", "set", "user", "true", "--identity", "Worker"}, "", "identity meta set user true --identity NAME"},
			{[]string{"identity", "meta", "rm", "user", "--identity", "Ada"}, "", "identity meta set user true --identity NAME"},
			{[]string{"identity", "meta", "apply", "--identity", "Worker"}, string(apply), "identity meta set user true --identity NAME"},
			{[]string{"mv", "Ada", "Eve"}, "", "mv Ada NAME"},
			{[]string{"identity", "mv", "Ada", "Eve"}, "", "mv Ada NAME"},
			{[]string{"api"}, marks(worker), ""},
			{[]string{"api"}, renames(ada, "Ada", "Eve"), ""},
		} {
			status := 5
			if tc.args[0] == "api" {
				status = 1
			}
			fault := run(app, tc.input, status, tc.args...)["error"].(map[string]any)
			message, _ := fault["message"].(string)
			suggestion, _ := fault["suggestion"].(string)
			if fault["code"] != core.HumanRequired || !strings.HasSuffix(message, "Nothing changed.") || !strings.HasSuffix(suggestion, tc.command) {
				t.Errorf("%s %v: %v", caller, tc.args, fault)
			}
		}
	}
	if after := state(); after != before {
		t.Fatalf("a refused change was stored:\n%s\nbefore:\n%s", after, before)
	}

	// An agent keeps everything that says nothing about the user.
	run(agent, "", 0, "identity", "meta", "set", "team", "true", "--identity", "Ada")
	run(agent, "", 0, "mv", "Ada", "Ada")
	run(agent, "", 0, "mv", "Worker", "Builder")
	run(agent, renames(worker, "Builder", "Worker"), 0, "api")
	// The person renames their own identity.
	run(person, renames(ada, "Ada", "Eve"), 0, "api")
	run(person, "", 0, "mv", "Eve", "Ada")
}
