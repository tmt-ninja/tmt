package cli

import (
	"context"
	"fmt"
	"io"
	"math"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const (
	// endingAgentLimit is how long resume lets an agent end whose pane is gone.
	endingAgentLimit = 10 * time.Second
	endingAgentPoll  = 50 * time.Millisecond
)

// readEndedResumeSnapshot reads the member to resume and refuses one whose agent
// runs. After a wait it reads and checks again: the old launcher has written its
// end, and another resume that waited too may have started the member. The
// returned rows are the ones that were checked, and every later step compares
// them, so of two such resumes only one starts.
func (b bindingCLI) readEndedResumeSnapshot(ctx context.Context, selection identitySelection, stderr io.Writer) (*core.ResumeSnapshot, *output.Failure) {
	for {
		snapshot, failure := readResumeSnapshot(ctx, b.store, selection, true)
		if failure != nil || snapshot == nil || snapshot.Selected == nil {
			return snapshot, failure
		}
		if snapshot.PriorBinding == nil {
			agent, failure := b.unboundAgent(ctx, *snapshot)
			if agent == nil || failure != nil {
				return snapshot, failure
			}
			if b.awaitEnd(ctx, []core.ProcessIncarnation{*agent}, endingAgentLimit, stderr, fmt.Sprintf(
				"%s's agent still runs in process %d, in a pane that TMT no longer tracks. Waiting for it to end.", snapshot.Identity.Name, agent.PID)) >= 0 {
				return nil, unboundRunning(snapshot.Identity.Name, *agent)
			}
			continue
		}
		session := snapshot.PriorBinding.Session.ProviderSessionID
		if session == nil || *session != snapshot.Selected.ProviderSession {
			return snapshot, nil
		}
		failure = preflightResume(ctx, b.process, *snapshot)
		if failure == nil {
			return snapshot, nil
		}
		if failure.Reason != agentAlive {
			return nil, b.alreadyRunning(failure, *snapshot)
		}
		ended, waited := b.awaitEndingAgent(ctx, *snapshot, endingAgentLimit, stderr)
		if waited != nil {
			return nil, waited
		}
		if !ended {
			return nil, b.alreadyRunning(failure, *snapshot)
		}
	}
}

// awaitEndingAgent lets the member's previous agent end when its pane is proven
// gone, for example after its host was killed (#8875). An agent saves its
// conversation before it exits, and a second one must not start on it earlier.
// It waits for the exact recorded processes: the agent, and the launcher that
// still writes that end. ended is false for an agent that is not ending: its
// pane is still there, or nothing proves that it is gone.
func (b bindingCLI) awaitEndingAgent(ctx context.Context, snapshot core.ResumeSnapshot, limit time.Duration, stderr io.Writer) (ended bool, failure *output.Failure) {
	old := snapshot.PriorBinding
	if old == nil || old.Session.Runtime == nil || b.process == nil {
		return false, nil
	}
	if state, _ := core.EvaluateBinding(snapshot.Identity, old, b.probePriorBinding(ctx, b.root, *old)); state != core.BindingEndpointLost {
		return false, nil
	}
	waiting := []core.ProcessIncarnation{*old.Session.Runtime}
	if old.Session.LaunchOwner != nil {
		waiting = append(waiting, *old.Session.LaunchOwner)
	}
	name := snapshot.Identity.Name
	left := b.awaitEnd(ctx, waiting, limit, stderr, fmt.Sprintf(
		"%s's old pane is gone and its previous agent is still ending. Waiting for it.", name))
	if left < 0 {
		return true, nil
	}
	what := "previous agent"
	if left > 0 {
		what = "previous agent's launcher"
	}
	failure = bindingFailure("RUNTIME_CONFLICT", fmt.Sprintf(
		"%s was not started and nothing was changed: its pane is gone, but its %s still runs in process %d. A second agent on the same session could damage the conversation.",
		name, what, waiting[left].PID), 5)
	failure.Suggestion = fmt.Sprintf("End it with: kill %d; then run: %s resume -- %s",
		waiting[left].PID, flavor.Binary, core.CommandWord(string(name)))
	return false, failure
}

// awaitEnd says why it waits, then waits for each exact process to end. It
// answers the one that is left at the limit, or -1.
func (b bindingCLI) awaitEnd(ctx context.Context, waiting []core.ProcessIncarnation, limit time.Duration, stderr io.Writer, notice string) int {
	_ = warn(stderr, notice)
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for i, process := range waiting {
		for !b.processGone(ctx, process) {
			timer := time.NewTimer(endingAgentPoll)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return i
			}
		}
	}
	return -1
}

// unboundAgent is the process of a member's session that still runs although
// the member has no pane: its host lost the marker, or another command cleared
// the lost pane while the agent was ending (#8731, #8844). Only positive proof
// of the process that the session's last hook reported counts. A shared Codex
// server outlives its sessions and proves nothing.
func (b bindingCLI) unboundAgent(ctx context.Context, snapshot core.ResumeSnapshot) (*core.ProcessIncarnation, *output.Failure) {
	if snapshot.PriorBinding != nil || snapshot.Selected == nil || b.process == nil || snapshot.Selected.Mode == core.ResumeRuntimeShared {
		return nil, nil
	}
	var display *core.RuntimeDisplay
	if err := b.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		display, err = tx.Bindings().ReadRuntimeDisplay(snapshot.Identity.ID)
		return err
	}); err != nil {
		return nil, resumeStoreFailure()
	}
	if display == nil || display.Activity == nil || display.Driver != snapshot.Selected.Driver ||
		display.Activity.Session != snapshot.Selected.ProviderSession {
		return nil, nil
	}
	recorded := display.Activity.Runtime
	if recorded.PID == 0 || recorded.PID > math.MaxInt32 {
		return nil, nil
	}
	expected := runtime.Incarnation{PID: int(recorded.PID), Start: recorded.StartIdentity}
	observed, err := b.process(ctx, expected.PID)
	if err != nil || observed.State != runtime.Alive && observed.State != runtime.Suspended || !observed.Incarnation.Same(expected) {
		return nil, nil
	}
	return &recorded, nil
}

// unboundSessionRunning refuses a move while such an agent runs.
func (b bindingCLI) unboundSessionRunning(ctx context.Context, snapshot *core.ResumeSnapshot) *output.Failure {
	if snapshot == nil {
		return nil
	}
	agent, failure := b.unboundAgent(ctx, *snapshot)
	if agent == nil || failure != nil {
		return failure
	}
	return unboundRunning(snapshot.Identity.Name, *agent)
}

func unboundRunning(name core.Name, agent core.ProcessIncarnation) *output.Failure {
	failure := bindingFailure("RUNTIME_CONFLICT", fmt.Sprintf(
		"%s's session still runs in process %d, in a pane that TMT no longer tracks. A second agent on it could damage the conversation."+noAgentLaunched,
		name, agent.PID), 5)
	failure.Suggestion = fmt.Sprintf("Exit that agent in its pane, or end it with: kill %d; then run: %s resume -- %s",
		agent.PID, flavor.Binary, core.CommandWord(string(name)))
	return failure
}

func (b bindingCLI) processGone(ctx context.Context, recorded core.ProcessIncarnation) bool {
	if recorded.PID == 0 || recorded.PID > math.MaxInt32 {
		return false
	}
	expected := runtime.Incarnation{PID: int(recorded.PID), Start: recorded.StartIdentity}
	observed, err := b.process(ctx, expected.PID)
	return err == nil && observed.Match(expected) == runtime.Gone
}
