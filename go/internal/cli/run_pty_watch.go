package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

const (
	// startSeenLimit is how long a detached start watches an agent that does not
	// report itself, for example one that asks a question first. Still running
	// then, it counts as started. Agents that fail end within a few seconds.
	startSeenLimit = 5 * time.Second
	startSeenPoll  = 100 * time.Millisecond
)

// watchStart answers how the agent of a confirmed launch ended when it did not
// stay. The launch is confirmed when its process exists, and an agent that
// cannot start still needs a moment to end.
func (app application) watchStart(ctx context.Context, root home.Root, started pty.StartedMember) *pty.LaunchExited {
	ctx, cancel := context.WithTimeout(ctx, startSeenLimit)
	defer cancel()
	b := newBindingCLI(app.store, app.caller.lookup)
	for ; ctx.Err() == nil; waitPoll(ctx, startSeenPoll) {
		snapshot, failure := app.resumeSnapshot(ctx, root, string(started.IdentityID))
		if failure != nil || snapshot == nil {
			continue
		}
		binding := snapshot.PriorBinding
		if binding == nil || binding.ID != started.BindingID || binding.Session.PlainProgram != nil {
			return nil
		}
		state, err := pty.ReadTerminalState(ctx, root, snapshot.Identity, *binding)
		if err == nil && state.Ended != nil {
			screen, _ := pty.CapturePane(ctx, binding.Server.Socket, binding.PaneID, 0)
			return &pty.LaunchExited{Status: *state.Ended, Output: pty.TailLines(strings.TrimSpace(screen), startTailLines)}
		}
		// The agent reported this conversation itself and runs. After its end the
		// launcher settles the conversation first and the binding later, so in
		// between the records alone look the same.
		if session := snapshot.Selected; err == nil && binding.Session.RuntimeState == "running" && binding.Session.ProviderSessionID != nil &&
			session != nil && session.PendingAtMs == nil && session.ProviderSession == *binding.Session.ProviderSessionID &&
			binding.Session.Runtime != nil && !b.processGone(ctx, *binding.Session.Runtime) {
			return nil
		}
	}
	return nil
}

const startTailLines = 12

func waitPoll(ctx context.Context, poll time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(poll):
	}
}

// resumeSnapshot reads a member for a command that holds no store yet.
func (app application) resumeSnapshot(ctx context.Context, root home.Root, name string) (*core.ResumeSnapshot, *output.Failure) {
	store := app.store
	if store == nil {
		opened, err := storage.Open(ctx, root)
		if err != nil {
			return nil, resumeStoreFailure()
		}
		defer opened.Close()
		store = opened
	}
	return readResumeSnapshot(ctx, store, identitySelection{explicit: &name}, true)
}

// runningElsewhere refuses a built-in start of a member whose agent runs or is
// suspended in an open pane, before anything is launched. The launch itself
// checks again; it also waits for an agent whose pane is gone.
func (app application) runningElsewhere(ctx context.Context, root home.Root, name string) *output.Failure {
	snapshot, failure := app.resumeSnapshot(ctx, root, name)
	if failure != nil || snapshot == nil || snapshot.PriorBinding == nil {
		return nil
	}
	b := newBindingCLI(app.store, app.caller.lookup).forStart()
	b.root = root
	failure = preflightResume(ctx, b.process, *snapshot)
	if failure == nil || failure.Reason == "" {
		return nil
	}
	if state, _ := core.EvaluateBinding(snapshot.Identity, snapshot.PriorBinding, b.probePriorBinding(ctx, root, *snapshot.PriorBinding)); state != core.BindingActive {
		return nil
	}
	return b.alreadyRunning(failure, *snapshot)
}

// settledTerminal reads a member's built-in terminal. Between the end of an
// agent and the report of its launcher the terminal still answers running, so
// it is read again until both agree.
func (app application) settledTerminal(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding) (pty.TerminalState, error) {
	b := newBindingCLI(app.store, app.caller.lookup)
	for end := time.Now().Add(settleLaunchLimit); ; waitPoll(ctx, endingAgentPoll) {
		state, err := pty.ReadTerminalState(ctx, root, identity, binding)
		if err != nil || state.Ended != nil || state.Shell || binding.Session.Runtime == nil ||
			!b.processGone(ctx, *binding.Session.Runtime) || ctx.Err() != nil || time.Now().After(end) {
			return state, err
		}
	}
}

// resumeEnded reports a built-in resume that did not stay. What its launcher
// and the agent wrote names the cause and the next step.
func resumeEnded(name string, exited *pty.LaunchExited) *output.Failure {
	code, outcome := launchOutcome(exited)
	message := fmt.Sprintf("%s did not start (%s).", name, outcome)
	tail := strings.TrimSpace(exited.Output)
	if tail != "" {
		message += "\n" + tail
	}
	failure := bindingFailure("COMMAND_EXITED", message, max(code, 1))
	if tail == "" {
		failure.Suggestion = "Look at its terminal with: " + flavor.Binary + " attach -- " + core.CommandWord(name)
	}
	return failure
}

func launchOutcome(exited *pty.LaunchExited) (int, string) {
	value := int(exited.Status.Value)
	if exited.Status.Kind == ptyprotocol.ExitSignal {
		return min(max(128+value, 1), 255), fmt.Sprintf("signal %d", value)
	}
	return min(max(value, 0), 255), fmt.Sprintf("exit status %d", value)
}

func launchExited(err error) *pty.LaunchExited {
	var exited *pty.LaunchExited
	_ = errors.As(err, &exited)
	return exited
}

// nameRuns words runningElsewhere for a start under a name that is taken: the
// member is not resumed, so what helps is to go there or to move it.
func (app application) nameRuns(ctx context.Context, root home.Root, name string, refused *output.Failure) *output.Failure {
	snapshot, failure := app.resumeSnapshot(ctx, root, name)
	if failure != nil || snapshot == nil || snapshot.PriorBinding == nil || refused.Code != "ALREADY_RUNNING" {
		return refused // Paused: it says how the agent goes on.
	}
	store := app.store
	if store == nil {
		opened, err := storage.Open(ctx, root)
		if err != nil {
			return refused
		}
		defer opened.Close()
		store = opened
	}
	return newBindingCLI(store, app.caller.lookup).nameActive(ctx, snapshot.Identity, *snapshot.PriorBinding, true)
}

// startedLate looks once more after a start that was not confirmed. The pane was
// made for this start alone, so a member that is bound to it with an agent that
// runs is this start's, and no other proof counts.
func (app application) startedLate(ctx context.Context, root home.Root, name string, launch error) *pty.StartedMember {
	var unconfirmed *pty.LaunchUnconfirmed
	if !errors.As(launch, &unconfirmed) {
		return nil
	}
	snapshot, failure := app.resumeSnapshot(context.WithoutCancel(ctx), root, name)
	if failure != nil || snapshot == nil || snapshot.PriorBinding == nil {
		return nil
	}
	binding := snapshot.PriorBinding
	b := newBindingCLI(app.store, app.caller.lookup)
	if binding.Server.Host != "pty" || binding.PaneID != unconfirmed.Pane || binding.Session.RuntimeState != "running" || !b.agentRuns(ctx, *binding) {
		return nil
	}
	return &pty.StartedMember{IdentityID: snapshot.Identity.ID, BindingID: binding.ID, Pane: binding.PaneID, Name: snapshot.Identity.Name, Socket: binding.Server.Socket}
}
