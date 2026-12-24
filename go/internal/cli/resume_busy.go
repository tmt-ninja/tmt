package cli

import (
	"context"
	"fmt"
	"math"
	"os"
	"reflect"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// resumeAttempts bounds how often a resume looks at a member that changed
// between its check and its bind, although nothing starts it: any command that
// finds a lost pane clears its record, `tmt ls` too (#8844). No agent was
// launched then, so the resume checks everything again instead of leaving the
// member behind.
const resumeAttempts = 3

// startedElsewhere is the refusal of a resume whose member another command
// starts right now: it holds a pane for it, or its launcher runs in one. A
// launcher in the member's own pane shows only in its launch, because the
// binding still names the agent that ended there. seen is the launcher that is
// recorded as starting there although it is gone.
func (b bindingCLI) startedElsewhere(ctx context.Context, selection identitySelection) (seen *core.ProcessIncarnation, failure *output.Failure) {
	var identity *core.Identity
	var held *core.BindingReservation
	var bound *core.Binding
	var starting *core.ProcessIncarnation
	if err := b.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		if identity, err = resolveResumeIdentity(tx, selection); err != nil {
			return err
		}
		if held, err = tx.Bindings().FindReservationByIdentity(identity.ID); err != nil {
			return err
		}
		if bound, err = tx.Bindings().FindByIdentity(identity.ID); err != nil || bound == nil {
			return err
		}
		starting, err = tx.Bindings().FindStartingLaunch(bound.ID, b.now())
		return err
	}); err != nil {
		return nil, nil
	}
	var target core.Binding
	switch {
	case held != nil && held.Publisher.PID != uint64(os.Getpid()) && !b.stalePublisher(ctx, *held):
		target = held.Target
	case bound != nil && bound.Session.Runtime == nil && bound.Session.LaunchOwner != nil &&
		bound.Session.LaunchOwner.PID != uint64(os.Getpid()) && !b.processGone(ctx, *bound.Session.LaunchOwner):
		target = *bound
	case starting != nil && bound.Session.Runtime == nil && bound.Session.LaunchOwner == nil &&
		starting.PID != uint64(os.Getpid()) && !b.launcherDead(ctx, *starting):
		// Its agent may run already and only its record be late (#9066).
		target = *bound
	case starting != nil && bound.Session.Runtime != nil && starting.PID != uint64(os.Getpid()) &&
		!b.processGone(ctx, *starting) && b.processGone(ctx, *bound.Session.Runtime):
		target = *bound
	default:
		return starting, nil
	}
	return nil, b.startingElsewhere(identity.Name, target)
}

func (b bindingCLI) startingElsewhere(name core.Name, target core.Binding) *output.Failure {
	failure := bindingFailure("ALREADY_RUNNING", fmt.Sprintf(
		"Another command is starting %s in %s pane %s."+noAgentLaunched, name, target.Server.Host, target.PaneID), 5)
	failure.Suggestion = "If no agent comes up there, press Ctrl-C in that pane and run this command again. Go to it with: " +
		b.reachCommand(name, target)
	return failure
}

// startedInstead is the answer of a start that lost: another command has
// started the member, or is starting it, since this one checked. checked is the
// binding that this command saw or made, or nil. It answers nil when nobody
// started the member.
func (b bindingCLI) startedInstead(ctx context.Context, id core.IdentityID, checked *core.Binding) *output.Failure {
	selection := identitySelection{explicit: new(string(id))}
	if _, other := b.startedElsewhere(ctx, selection); other != nil {
		return other
	}
	now, failure := readResumeSnapshot(ctx, b.store, selection, false)
	if failure != nil || now.PriorBinding == nil {
		return nil
	}
	current := now.PriorBinding
	if checked != nil && current.ID == checked.ID && reflect.DeepEqual(current.Session.Runtime, checked.Session.Runtime) {
		return nil
	}
	if current.Session.Runtime == nil {
		// Its launcher has the pane and begins the launch next.
		return b.startingElsewhere(now.Identity.Name, *current)
	}
	if failure := preflightResume(ctx, b.process, *now); failure != nil && failure.Reason != "" {
		return b.alreadyRunning(failure, *now)
	}
	return nil
}

// slowStart names the tmux command that did not answer when a start is refused
// because its pane is not known. That command is never sent again here: it may
// still have changed the pane.
func (b bindingCLI) slowStart(failure *output.Failure) *output.Failure {
	if b.slow == nil || *b.slow == "" || failure.Code != "PANE_NOT_FOUND" && failure.Message != bindingUnverified().Message {
		return failure
	}
	slow := *failure
	slow.Message = fmt.Sprintf("tmux did not answer within %d s to its command %s, so no agent was launched.",
		int(tmux.RequiredCallerTimeout.Seconds()), *b.slow)
	if *b.slow == "set-option" || *b.slow == "if-shell" {
		slow.Message += " It is not known whether tmux still marked the pane."
	}
	slow.Suggestion = "Run the same command again when the computer is less busy."
	return &slow
}

// launcherDead needs proof: a launch that is suspended or cannot be observed may
// still have an agent. One that ended and is not reaped has none.
func (b bindingCLI) launcherDead(ctx context.Context, owner core.ProcessIncarnation) bool {
	if b.processGone(ctx, owner) {
		return true
	}
	if owner.PID == 0 || owner.PID > math.MaxInt32 {
		return false
	}
	observed, err := b.process(ctx, int(owner.PID))
	return err == nil && observed.State == runtime.UnreapedZombie
}
