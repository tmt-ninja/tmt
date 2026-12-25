//go:build darwin || linux

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/api"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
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
	observer := runtime.Observer{Process: process.Runner{}}
	program, self := proofProgram(t, observer), proofProcess(t, observer, os.Getpid())
	var entry bindingEntry
	var binding *core.Binding
	join := func() {
		t.Helper()
		if report := cli.run(ctx, add); report.ExitStatus() != 0 {
			t.Fatal(report.JSON())
		}
		var err error
		if entry, err = cli.findEntry(ctx, "Worker"); err != nil {
			t.Fatal(err)
		}
		if err := store.Write(ctx, func(tx ports.StoreTx) error {
			var err error
			binding, err = tx.Bindings().AdmitPlainLaunch(ports.PlainAdmission{Expected: *entry.binding, Owner: *self,
				Runtime: *program, PlainProgram: new("sleep"), Outcome: ports.PlainRunning, ObservedAtMs: cli.now()})
			return err
		}); err != nil || binding == nil {
			t.Fatalf("admission: %v", err)
		}
	}
	join()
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

	extra := serveExtraTerminal(t, root, entry.identity.ID, "term_3100477f93aa4621ba06dc93221d0246")
	removed := call(person, "identity.remove", anyway(*program))
	if terminals, _ := removed["terminalsLeft"].([]any); len(terminals) != 1 || terminals[0] != extra {
		t.Fatalf("the answer does not name the extra terminal: %v", removed)
	}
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

	// tmt rm carries out a yes the same way.
	join()
	extra = serveExtraTerminal(t, root, entry.identity.ID, "term_3100477f93aa4621ba06dc93221d0247")
	cli.ask = func(string) personAnswer { return saidYes }
	report := cli.remove(ctx, "Worker", true)
	var said bytes.Buffer
	if err := report.Human(&said); err != nil {
		t.Fatal(err)
	}
	if document := bindingTestJSON(t, report); fmt.Sprint(document["terminalsLeft"]) != "["+extra+"]" || !strings.Contains(said.String(), extra+" still run too") {
		t.Fatalf("rm anyway: %v, %s", document, said.String())
	}
	if left := pty.ListAuxiliary(ctx, root, []core.IdentityID{entry.identity.ID})[entry.identity.ID]; len(left) != 1 {
		t.Fatalf("the extra terminal did not go on: %v", left)
	}
}

// rm on a person's own terminal asks one question about an agent that runs, and
// a yes stops it and deletes the member (#9100). Without a person nothing changes.
func TestRemoveAsksToStop(t *testing.T) {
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
	add, failure := parse([]string{"add", pane, "Worker", "--save"})
	if failure != nil {
		t.Fatal(failure)
	}
	if report := cli.run(ctx, add); report.ExitStatus() != 0 {
		t.Fatal(report.JSON())
	}
	entry, err := cli.findEntry(ctx, "Worker")
	if err != nil {
		t.Fatal(err)
	}
	observer := runtime.Observer{Process: process.Runner{}}
	// The launcher of the member's terminal, and the program that it started.
	pids := filepath.Join(t.TempDir(), "pids")
	server.Run("send-keys", "-t", pane, "/bin/sh -c '/bin/sleep 60 & echo $$ $! > "+pids+"; wait; read line'", "Enter")
	var launcher, started int
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if written, err := os.ReadFile(pids); err == nil {
			if n, _ := fmt.Sscan(string(written), &launcher, &started); n == 2 {
				break
			}
		}
		if time.Now().After(end) {
			t.Fatal("the program did not start")
		}
	}
	program, owner := proofProcess(t, observer, started), proofProcess(t, observer, launcher)
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		_, err := tx.Bindings().AdmitPlainLaunch(ports.PlainAdmission{Expected: *entry.binding, Owner: *owner,
			Runtime: *program, PlainProgram: new("sleep"), Outcome: ports.PlainRunning, ObservedAtMs: cli.now()})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var questions []string
	var answers []personAnswer
	cli.ask = func(question string) personAnswer {
		questions = append(questions, question)
		if len(questions) > len(answers) {
			t.Fatalf("asked too often: %q", questions)
		}
		return answers[len(questions)-1]
	}
	stops := 0
	cli.stop = func(context.Context, bindingCLI, core.Identity, core.Binding) *output.Failure {
		stops++
		return stopRefusal("PROCESS_ERROR", "It could not be stopped.")
	}
	refused := func(force bool, code string, asked int, given ...personAnswer) *output.Failure {
		t.Helper()
		questions, answers = nil, given
		failure, ok := cli.remove(ctx, "Worker", force).(*output.Failure)
		if !ok || failure.Code != code || len(questions) != asked {
			t.Fatalf("%v: %+v after %q", given, failure, questions)
		}
		if entry, err := cli.findEntry(ctx, "Worker"); err != nil || entry.identity == nil {
			t.Fatalf("the member is gone: %v", err)
		}
		return failure
	}
	// Nobody to ask: as before.
	refused(false, "CONFIRMATION_REQUIRED", 2, notAsked, notAsked)
	refused(true, "AGENT_RUNNING", 2, notAsked, notAsked)
	// A no.
	if failure := refused(false, "AGENT_RUNNING", 1, saidNo); !strings.Contains(failure.Message, "Nothing was stopped or removed") || stops != 0 {
		t.Fatalf("a no: %+v, %d stops", failure, stops)
	}
	if !strings.Contains(questions[0], "Worker's agent is still running. Stop it and delete Worker?") {
		t.Fatalf("question %q", questions[0])
	}
	// The stop fails: the person can still delete, or not.
	refused(false, "AGENT_RUNNING", 2, saidYes, saidNo)
	if stops != 1 || !strings.Contains(questions[1], "It could not be stopped. Worker is not deleted. Its agent may still run") {
		t.Fatalf("%d stops, %q", stops, questions)
	}

	// A yes stops exactly that program, and the member goes with one question.
	app := personApplication()
	app.store = store
	cli.stop = app.stopToRemove
	questions, answers = nil, []personAnswer{saidYes}
	report := cli.remove(ctx, "Worker", false)
	if report.ExitStatus() != 0 || len(questions) != 1 {
		t.Fatalf("rm: %v after %q", report.JSON(), questions)
	}
	if seen, err := observer.Observe(ctx, int(program.PID)); err != nil || seen.Match(runtime.Incarnation{PID: int(program.PID), Start: program.StartIdentity}) != runtime.Gone {
		t.Fatalf("the program still runs: %+v, %v", seen, err)
	}
	if entry, err := cli.findEntry(ctx, "Worker"); err != nil || entry.identity != nil {
		t.Fatalf("the member is still there: %+v, %v", entry, err)
	}
}

// A temporary member whose pane closes with the stop is retired by whoever lists
// members first. The person's yes still deletes it, and what is left goes too.
func TestRemoveRetired(t *testing.T) { // A short name: a socket's path has little room.
	for _, moment := range []string{"after the stop", "during the stop", "before the remove"} {
		removeRetired(t, moment)
	}
}

func removeRetired(t *testing.T, moment string) {
	ctx := t.Context()
	server := tmuxtest.Start(t)
	pane := strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
	pid := strings.TrimSpace(server.Run("display-message", "-p", "#{pid}"))
	root, store := bindingCommandWorld(t)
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
	entry, err := cli.findEntry(ctx, "Worker")
	if err != nil || entry.identity.Lifetime != core.LifetimeTemporary {
		t.Fatalf("%+v, %v", entry, err)
	}
	self := proofProcess(t, runtime.Observer{Process: process.Runner{}}, os.Getpid())
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		_, err := tx.Bindings().AdmitPlainLaunch(ports.PlainAdmission{Expected: *entry.binding, Owner: *self,
			Runtime: *self, PlainProgram: new("sleep"), Outcome: ports.PlainRunning, ObservedAtMs: cli.now()})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	serveExtraTerminal(t, root, entry.identity.ID, "term_3100477f93aa4621ba06dc93221d0248")
	waits, done := waitForStore(ctx, root, "Worker")
	defer done()
	asked := 0
	cli.ask = func(string) personAnswer { asked++; return saidYes }
	ended := false
	var meanwhile func()
	cli.process = func(ctx context.Context, pid int) (runtime.Observation, error) {
		if ended {
			if meanwhile != nil {
				meanwhile()
				meanwhile = nil
			}
			return runtime.Observation{State: runtime.Gone}, nil
		}
		return runtime.Observer{Process: process.Runner{}}.Observe(ctx, pid)
	}
	retire := func(ctx context.Context, b bindingCLI, identity core.Identity) {
		if err := store.Write(ctx, func(tx ports.StoreTx) error {
			current, err := currentListEntry(tx, identity.ID)
			if err != nil {
				return err
			}
			_, err = reconcileBindingEntry(tx, current, core.BindingEndpointLost, b.now())
			return err
		}); err != nil {
			t.Error(err)
		}
	}
	cli.stop = func(ctx context.Context, b bindingCLI, identity core.Identity, binding core.Binding) *output.Failure {
		ended = true
		switch moment {
		case "before the remove":
			// The remove looks at the agent, and somebody lists members meanwhile.
			meanwhile = func() { retire(ctx, b, identity) }
			return nil
		case "during the stop":
			retire(ctx, b, identity)
			return bindingFailure("IDENTITY_ERROR", "Could not mark the recorded agent ended; it may have already stopped.", 1)
		}
		retire(ctx, b, identity)
		return nil
	}
	report := cli.remove(ctx, "Worker", false)
	if document := bindingTestJSON(t, report); report.ExitStatus() != 0 || document["removed"] != true || asked != 1 {
		t.Fatalf("%s: rm after %d questions: %v", moment, asked, document)
	}
	if left := pty.ListAuxiliary(ctx, root, []core.IdentityID{entry.identity.ID})[entry.identity.ID]; len(left) != 0 {
		t.Fatalf("%s: its extra terminal goes on: %v", moment, left)
	}
	if storage.StillWanted(waits) {
		t.Fatalf("%s: a start that waits for it is not called off", moment)
	}
}

// A saved member that has no agent: a person is asked, a script needs --force.
func TestRemoveAsksInsteadOfForce(t *testing.T) {
	ctx := t.Context()
	root, store := bindingCommandWorld(t)
	cli := newBindingCLI(store, func(string) (string, bool) { return "", false })
	cli.root = root
	identity := core.Identity{ID: "60000000-0000-4000-8000-000000000012", Name: "Worker", CanonicalName: "worker", Lifetime: core.LifetimeSaved}
	if err := store.Write(ctx, func(tx ports.StoreTx) error { return tx.Identities().Insert(identity, 1000) }); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		answer  personAnswer
		message string
	}{{notAsked, "requires --force"}, {saidNo, "Worker was not deleted."}, {saidYes, ""}} {
		cli.ask = func(question string) personAnswer {
			if !strings.HasPrefix(question, "Delete Worker? ") {
				t.Fatalf("question %q", question)
			}
			return step.answer
		}
		failure, refused := cli.remove(ctx, "Worker", false).(*output.Failure)
		if refused != (step.answer != saidYes) || refused && !strings.Contains(failure.Message, step.message) {
			t.Fatalf("answer %d: %+v", step.answer, failure)
		}
	}
	if entry, err := cli.findEntry(ctx, "Worker"); err != nil || entry.identity != nil {
		t.Fatalf("the member is still there: %+v, %v", entry, err)
	}
}

// serveExtraTerminal gives the member an extra terminal, until the test ends.
func serveExtraTerminal(t *testing.T, root home.Root, member core.IdentityID, id string) string {
	t.Helper()
	observed, err := runtime.Observer{Process: process.Runner{}}.Observe(t.Context(), os.Getpid())
	if err != nil || observed.State != runtime.Alive {
		t.Fatalf("owner: %+v, %v", observed, err)
	}
	ctx, stop := context.WithTimeout(context.Background(), time.Minute)
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() {
		done <- pty.ServeAuxiliary(ctx, root, id, ptyprotocol.Size{Cols: 80, Rows: 24},
			ports.ProcessSpec{Path: "/bin/bash", Dir: root.Dir, Args: []string{"--noprofile", "--norc", "-c", "read line"}},
			pty.AuxiliaryOwner{Identity: member, Member: observed.Incarnation, CreatedMs: 42},
			func(uint32) error { close(ready); return nil })
	}()
	select {
	case <-ready:
	case err := <-done:
		stop()
		t.Fatalf("extra terminal: %v", err)
	}
	t.Cleanup(func() { stop(); <-done })
	return id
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
