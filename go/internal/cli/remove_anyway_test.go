//go:build darwin || linux

package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/api"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// A person may delete a member whose agent still runs. Nobody else may, it is
// only the agent of the question, and no process gets a signal (#9085).
func TestDeleteAnyway(t *testing.T) {
	ctx := t.Context()
	server := tmuxtest.Start(t)
	pane := strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
	pid := strings.TrimSpace(server.Run("display-message", "-p", "#{pid}"))
	root, store := bindingCommandWorld(t)
	for key, value := range map[string]string{"HOME": t.TempDir(), "XDG_CONFIG_HOME": t.TempDir(), flavor.EnvHome: root.Dir, "TMUX": "", "TMUX_PANE": ""} {
		t.Setenv(key, value)
	}
	cli := newBindingCLI(store, func(k string) (string, bool) {
		v, ok := map[string]string{"TMUX": server.Socket + "," + pid + ",0", "TMUX_PANE": pane}[k]
		return v, ok
	})
	cli.root = root
	add, failure := parse([]string{"add", pane, "Worker"})
	if failure != nil {
		t.Fatal(failure)
	}
	if report := cli.run(ctx, add); report.ExitStatus() != 0 {
		t.Fatal(report.JSON())
	}
	observer := runtime.Observer{Process: process.Runner{}}
	program, self := proofProgram(t, observer), proofProcess(t, observer, os.Getpid())
	entry, err := cli.findEntry(ctx, "Worker")
	if err != nil {
		t.Fatal(err)
	}
	var binding *core.Binding
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		var err error
		binding, err = tx.Bindings().AdmitPlainLaunch(ports.PlainAdmission{Expected: *entry.binding, Owner: *self,
			Runtime: *program, PlainProgram: new("sleep"), Outcome: ports.PlainRunning, ObservedAtMs: cli.now()})
		return err
	}); err != nil || binding == nil {
		t.Fatalf("admission: %v", err)
	}
	operation := func(next *core.MemberOperation) {
		t.Helper()
		if err := store.Write(ctx, func(tx ports.StoreTx) error { return writeOperation(tx, entry.identity.ID, next) }); err != nil {
			t.Fatal(err)
		}
	}
	person := personApplication()
	agent := person
	agent.caller.lookup = callerKindLookup(map[string]string{"TMT_AGENT": ""})
	call := func(app application, name string, input map[string]any) map[string]any {
		t.Helper()
		input["identityId"], input["expectedName"] = entry.identity.ID, "Worker"
		body, err := json.Marshal(map[string]any{"version": 1, "operation": name, "input": input})
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "stdin")
		if err := os.WriteFile(path, body, 0o600); err != nil {
			t.Fatal(err)
		}
		if app.stdin, err = os.Open(path); err != nil {
			t.Fatal(err)
		}
		defer app.stdin.Close()
		var stdout, stderr bytes.Buffer
		var document map[string]any
		app.run(ctx, []string{"api"}, &stdout, &stderr)
		if err := json.Unmarshal(stdout.Bytes(), &document); err != nil {
			t.Fatalf("%v: %s%s", err, &stdout, &stderr)
		}
		if fault, ok := document["error"].(map[string]any); ok {
			return fault
		}
		return document
	}
	anyway := func(process core.ProcessIncarnation) map[string]any {
		return map[string]any{"anyway": map[string]any{"bindingId": binding.ID, "process": process.PID, "processStart": process.StartIdentity}}
	}

	// The refusal of an ordinary remove names the agent to ask about.
	refused := call(person, "identity.remove", map[string]any{})
	left, _ := refused["agent"].(map[string]any)
	if refused["code"] != "AGENT_RUNNING" || left["bindingId"] != string(binding.ID) || left["pane"] != pane || left["process"] != float64(program.PID) {
		t.Fatalf("ordinary remove: %v", refused)
	}
	if got := call(agent, "identity.remove", anyway(*program)); got["code"] != core.HumanRequired {
		t.Fatalf("an agent deleted: %v", got)
	}
	other := map[string]any{"bindingId": binding.ID, "host": "tmux", "pane": pane, "process": program.PID, "processStart": "an earlier one"}
	if got := call(agent, "identity.stop", map[string]any{"close": true, "now": true, "agent": other}); got["code"] != core.HumanRequired {
		t.Fatalf("an agent stopped at once: %v", got)
	}
	look := call(agent, "identity.stop", map[string]any{"close": true, "check": true})
	if found, _ := look["agent"].(map[string]any); look["outcome"] != "running" || found["process"] != float64(program.PID) || found["processStart"] != program.StartIdentity {
		t.Fatalf("look: %v", look)
	}
	if got := call(person, "identity.stop", map[string]any{"close": true, "remove": true, "agent": other}); got["outcome"] != "conflict" {
		t.Fatalf("a stop for an earlier process with the same number: %v", got)
	}
	if got := call(person, "identity.stop", map[string]any{"close": true, "now": true}); got["code"] != "API_INPUT_INVALID" {
		t.Fatalf("a yes about no agent: %v", got)
	}
	if got := call(person, "identity.remove", anyway(*self)); got["code"] != "IDENTITY_CONFLICT" {
		t.Fatalf("another agent than the one asked about: %v", got)
	}
	earlier := core.ProcessIncarnation{PID: program.PID, StartIdentity: "an earlier one"}
	if got := call(person, "identity.remove", anyway(earlier)); got["code"] != "IDENTITY_CONFLICT" {
		t.Fatalf("an earlier process with the same number: %v", got)
	}
	operation(&core.MemberOperation{ID: "11111111-1111-4111-8111-111111111111", Kind: core.MemberRestart, State: core.OperationStarting,
		RequestedAtMs: 1, SinceMs: 1, Worker: self})
	if got := call(person, "identity.remove", anyway(*program)); got["code"] != "MEMBER_STARTING" {
		t.Fatalf("during a restart: %v", got)
	}
	operation(nil)
	if entry, err := cli.findEntry(ctx, "Worker"); err != nil || entry.binding == nil || entry.binding.ID != binding.ID {
		t.Fatalf("a refusal changed the member: %+v, %v", entry, err)
	}

	// tmt rm asks a person on their terminal; a no and an agent change nothing.
	question := ""
	for _, answer := range []personAnswer{notAsked, saidNo} {
		cli.ask = func(asked string) personAnswer { question = asked; return answer }
		failure, ok := cli.remove(ctx, "Worker", true).(*output.Failure)
		if !ok || failure.Code != "AGENT_RUNNING" || (answer == notAsked) != strings.Contains(failure.Suggestion, " rm --force -- Worker") {
			t.Fatalf("rm, answer %d: %+v", answer, failure)
		}
	}
	if !strings.Contains(question, fmt.Sprintf("tmux pane %s (process %d)", pane, program.PID)) || !strings.Contains(question, "stops nothing") {
		t.Fatalf("question %q", question)
	}

	removed := call(person, "identity.remove", anyway(*program))
	if left, _ = removed["agent"].(map[string]any); removed["outcome"] != "removed" || left["process"] != float64(program.PID) {
		t.Fatalf("delete anyway: %v", removed)
	}
	if proofProcess(t, observer, int(program.PID)).StartIdentity != program.StartIdentity {
		t.Fatal("the program did not go on")
	}
	if entry, err := cli.findEntry(ctx, "Worker"); err != nil || entry.identity != nil {
		t.Fatalf("the member is still there: %+v, %v", entry, err)
	}
	if marker := server.Run("show-options", "-pqv", "-t", pane, tmux.AgentOption); marker != "" {
		t.Fatalf("the pane still names the member: %s", marker)
	}
	// A start that was late finds nobody to run for.
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		late, err := tx.Bindings().AdmitPlainLaunch(ports.PlainAdmission{Expected: *binding, Owner: *self,
			Runtime: *program, PlainProgram: new("sleep"), Outcome: ports.PlainRunning, ObservedAtMs: cli.now()})
		if err == nil && late != nil {
			t.Error("a late start brought the member back")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// Whoever lists members between the close of the terminal and the remove drops
// the lost binding, and a temporary member with it. The delete still ends.
func TestDeleteAfterItsTerminalClosed(t *testing.T) {
	ctx := t.Context()
	_, store := bindingCommandWorld(t)
	cli := newBindingCLI(store, func(string) (string, bool) { return "", false })
	identity := core.Identity{ID: "60000000-0000-4000-8000-000000000011", Name: "Worker", CanonicalName: "worker", Lifetime: core.LifetimeSaved}
	if err := store.Write(ctx, func(tx ports.StoreTx) error { return tx.Identities().Insert(identity, 1000) }); err != nil {
		t.Fatal(err)
	}
	entry, err := cli.findEntry(ctx, "Worker")
	if err != nil {
		t.Fatal(err)
	}
	identity = *entry.identity
	asked := api.IdentityAnyway{BindingID: "33333333-3333-4333-8333-333333333333", Process: 4242, ProcessStart: "s1"}
	var failure *output.Failure
	if err := cli.retireAsked(ctx, identity, asked); !errors.As(err, &failure) || failure.Code != "IDENTITY_CONFLICT" {
		t.Fatalf("no terminal closed: %v", err)
	}
	asked.Close = true
	for range 2 { // The second time somebody else has taken the member out.
		if err := cli.retireAsked(ctx, identity, asked); err != nil {
			t.Fatal(err)
		}
		if entry, err := cli.findEntry(ctx, "Worker"); err != nil || entry.identity != nil {
			t.Fatalf("the member is still there: %+v, %v", entry, err)
		}
	}
}
