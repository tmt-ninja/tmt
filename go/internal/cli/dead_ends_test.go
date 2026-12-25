//go:build darwin || linux

package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/providerconfig"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// Refusals of #9100 that left a person without a next step.

func savedMember(t *testing.T, store ports.Store, id core.IdentityID, name string) core.Identity {
	t.Helper()
	identity := core.Identity{ID: id, Name: core.Name(name), CanonicalName: strings.ToLower(name), Lifetime: core.LifetimeSaved}
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error { return tx.Identities().Insert(identity, 1000) }); err != nil {
		t.Fatal(err)
	}
	return identity
}

// `tmt run claude claude` names the member claude, as the guide says; a bare
// provider keeps its automatic name.
func TestRunTakesAProviderAsTheName(t *testing.T) {
	root, store := bindingCommandWorld(t)
	app := application{store: store}
	for _, tc := range []struct {
		words []string
		auto  bool
	}{{[]string{"claude", "claude"}, false}, {[]string{"claude", "claude", "--resume"}, false}, {[]string{"claude"}, true}} {
		inv, auto, failure := app.selectRunCommand(t.Context(), root, invocation{operands: tc.words})
		if failure != nil || auto != tc.auto || !auto && strings.Join(inv.operands, " ") != strings.Join(tc.words, " ") {
			t.Fatalf("%q: %q, auto %t, %+v", tc.words, inv.operands, auto, failure)
		}
	}
}

func TestAnUnknownNameProposesTheOnlyCloseOne(t *testing.T) {
	_, store := bindingCommandWorld(t)
	cli := newBindingCLI(store, func(string) (string, bool) { return "", false })
	savedMember(t, store, "60000000-0000-4000-8000-000000000021", "Worker")
	savedMember(t, store, "60000000-0000-4000-8000-000000000022", "scout-1")
	savedMember(t, store, "60000000-0000-4000-8000-000000000023", "scout-2")
	for name, want := range map[string]core.Name{"wrker": "Worker", "Worker": "", "scout-3": "", "zebra": ""} {
		if got := cli.nearName(t.Context(), name); got != want {
			t.Errorf("%s: proposed %q, want %q", name, got, want)
		}
	}
	id := "wrker"
	_, failure := cli.reconcileResumeAfterDestinationCheck(t.Context(), identitySelection{explicit: &id}, &bytes.Buffer{}, func() bool { return true })
	if failure == nil || failure.Message != "No member is named wrker. Nothing was started." || failure.Suggestion != "Did you mean Worker? "+flavor.Binary+" resume -- Worker" {
		t.Fatalf("%+v", failure)
	}
}

func TestALaunchInsideTheMembersShellSaysToLeaveIt(t *testing.T) {
	process := core.ProcessIncarnation{PID: 4242, StartIdentity: "s1"}
	entry := bindingEntry{identity: &core.Identity{Name: "Scout"}, binding: &core.Binding{Session: core.BindingSessionState{Runtime: &process, PlainProgram: new("bash")}}}
	alive := func(context.Context, int) (runtime.Observation, error) {
		return runtime.Observation{State: runtime.Alive, Incarnation: runtime.Incarnation{PID: 4242, Start: "s1"}}, nil
	}
	_, failure := foregroundLaunchAdmissionWith(t.Context(), alive, nil, &entry, false, &bytes.Buffer{})
	if failure == nil || failure.Message != "This shell runs as the program of Scout. Nothing was started." ||
		failure.Suggestion != "Type exit to end this shell, then run the same command again, in another terminal if this one closes." {
		t.Fatalf("%+v", failure)
	}
}

func TestUnbindOutsideMembersSaysSo(t *testing.T) {
	root, store := bindingCommandWorld(t)
	app := personApplication()
	app.store = store
	failure, ok := app.runUnbind(t.Context(), root).(*output.Failure)
	if !ok || failure.Message != "This terminal belongs to no member. Nothing was unbound." || failure.Code != "PANE_NOT_FOUND" {
		t.Fatalf("%+v", failure)
	}
}

func TestAnotherHostSaysWhereToRunIt(t *testing.T) {
	root, _ := bindingCommandWorld(t)
	outside := runCallerHosts{outside: func() bool { return true }}
	_, failure := prepareAgentRun(t.Context(), root, invocation{operands: []string{"Worker", "claude"}, options: map[string]string{"host": "tmux"}},
		outside, providerconfig.Config{})
	if failure == nil || failure.Message != "This terminal is not in tmux. Nothing was started." ||
		failure.Suggestion != "Run the same command in a tmux pane, or leave out --host." {
		t.Fatalf("%+v", failure)
	}
}

func TestRestartRefusalsNameTheNextStep(t *testing.T) {
	self := proofProcess(t, runtime.Observer{Process: process.Runner{}}, os.Getpid())
	root, _ := bindingCommandWorld(t)
	pi := core.DriverName("pi")
	view := restartView{identity: core.Identity{Name: "Worker"}, binding: &core.Binding{Server: core.ServerEvidence{Host: "pty"}}}
	view.resume.PreferredDriver = &pi
	_, failure := application{}.prepareRestart(t.Context(), root, view, invocation{})
	if failure == nil || failure.Message != "The built-in terminal can start only Claude and Codex. Nothing was stopped. For pi, use a tmux, Herdr or Rex pane." {
		t.Fatalf("%+v", failure)
	}
	view.operation = &core.MemberOperation{Kind: core.MemberRestart, State: core.OperationStarting, Worker: self}
	_, failure = application{}.prepareRestart(t.Context(), root, view, invocation{})
	if failure == nil || failure.Suggestion != "Follow it with: "+flavor.Binary+" ls -- Worker" {
		t.Fatalf("%+v", failure)
	}
}

// A start whose confirmation did not arrive counts only when its own pane has
// the member's running agent.
func TestAnUnconfirmedStartIsLookedAtOnceMore(t *testing.T) {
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
	app := application{store: store, caller: callerSelector{lookup: callerKindLookup(nil)}}
	launch := &pty.LaunchUnconfirmed{Pane: pane, Cause: errors.New("no answer")}
	if late := app.startedLate(ctx, root, "Worker", launch); late != nil {
		t.Fatalf("a pane of another host without an agent counts: %+v", late)
	}
	if late := app.startedLate(ctx, root, "Worker", errors.New("another failure")); late != nil {
		t.Fatalf("another failure counts: %+v", late)
	}

	// The refusals for a name that is taken say where its member is.
	entry, err := cli.findEntry(ctx, "Worker")
	if err != nil {
		t.Fatal(err)
	}
	taken := cli.nameActive(ctx, *entry.identity, *entry.binding, true)
	if taken.Message != "Worker is already active in tmux pane "+pane+". Nothing was started or changed." ||
		taken.Suggestion != "Go to it with: "+flavor.Binary+" focus -- Worker" {
		t.Fatalf("%+v", taken)
	}
}
