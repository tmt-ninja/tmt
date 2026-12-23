package cli

import (
	"context"
	"fmt"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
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
// binding still names the agent that ended there.
func (b bindingCLI) startedElsewhere(ctx context.Context, selection identitySelection) *output.Failure {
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
		return nil
	}
	var target core.Binding
	switch {
	case held != nil && held.Publisher.PID != uint64(os.Getpid()) && !b.stalePublisher(ctx, *held):
		target = held.Target
	case bound != nil && bound.Session.Runtime == nil && bound.Session.LaunchOwner != nil &&
		bound.Session.LaunchOwner.PID != uint64(os.Getpid()) && !b.processGone(ctx, *bound.Session.LaunchOwner):
		target = *bound
	case starting != nil && bound.Session.Runtime != nil && starting.PID != uint64(os.Getpid()) &&
		!b.processGone(ctx, *starting) && b.processGone(ctx, *bound.Session.Runtime):
		target = *bound
	default:
		return nil
	}
	failure := bindingFailure("RUNTIME_CONFLICT", fmt.Sprintf(
		"Another command is starting %s in %s pane %s."+noAgentLaunched, identity.Name, target.Server.Host, target.PaneID), 5)
	failure.Suggestion = "Go to it with: " + flavor.Binary + " focus " + core.CommandWord(string(identity.Name))
	return failure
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
