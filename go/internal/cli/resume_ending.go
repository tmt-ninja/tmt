package cli

import (
	"context"
	"fmt"
	"io"
	"math"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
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
		waited, failure := b.awaitUnboundAgent(ctx, *snapshot, endingAgentLimit, resumeCommand(snapshot.Identity.Name), stderr)
		if failure != nil {
			return nil, failure
		}
		if waited {
			continue
		}
		if snapshot.PriorBinding == nil {
			return snapshot, nil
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
		ended, failed := b.awaitEndingAgent(ctx, *snapshot, endingAgentLimit, stderr)
		if failed != nil {
			return nil, failed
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
	end := fmt.Sprintf("kill %d", waiting[left].PID)
	if observed, err := b.process(ctx, int(waiting[left].PID)); err == nil && observed.State == runtime.Suspended {
		// A suspended process ends only once it goes on, and its pane is gone.
		end += fmt.Sprintf("; kill -CONT %d", waiting[left].PID)
	}
	failure.Suggestion = "End it with: " + end + "; then run: " + resumeCommand(name)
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

// sessionAgent is a process that ran a member's session and is not proven gone.
type sessionAgent struct {
	core.ProcessIncarnation
	state runtime.State // Alive, Suspended, or Unknown when it could not be read
}

// unboundAgent answers the process that may still run the selected session
// although the member's binding does not name it: `tmt unbind` or a rebind
// removed it, the host lost the marker, or another command cleared the lost
// pane while the agent was ending (#8731, #8844, #8964). It looks at the process
// of the session's last hook and at the one that the last removed binding
// recorded, and only proof that a process is gone clears it. The bound process
// is preflightResume's to check. A shared Codex server outlives its sessions
// and proves nothing.
func (b bindingCLI) unboundAgent(ctx context.Context, snapshot core.ResumeSnapshot) (*sessionAgent, *output.Failure) {
	selected := snapshot.Selected
	if selected == nil || b.process == nil || selected.Mode == core.ResumeRuntimeShared {
		return nil, nil
	}
	var recorded []core.ProcessIncarnation
	var bound *core.Binding
	if err := b.store.Read(ctx, func(tx ports.StoreTx) error {
		display, err := tx.Bindings().ReadRuntimeDisplay(snapshot.Identity.ID)
		if err != nil {
			return err
		}
		if display != nil && display.Activity != nil && display.Driver == selected.Driver &&
			display.Activity.Session == selected.ProviderSession {
			recorded = append(recorded, display.Activity.Runtime)
		}
		detached, err := tx.Bindings().FindDetachedAgent(snapshot.Identity.ID, selected.ProviderSession)
		if err != nil {
			return err
		}
		if detached != nil {
			recorded = append(recorded, *detached)
		}
		bound, err = tx.Bindings().FindByIdentity(snapshot.Identity.ID)
		return err
	}); err != nil {
		return nil, resumeStoreFailure()
	}
	for _, process := range recorded {
		// No process of this computer has a greater ID.
		if process.PID == 0 || process.PID > math.MaxInt32 ||
			bound != nil && bound.Session.Runtime != nil && *bound.Session.Runtime == process {
			continue
		}
		expected := runtime.Incarnation{PID: int(process.PID), Start: process.StartIdentity}
		observed, err := b.process(ctx, expected.PID)
		if err != nil {
			observed.State = runtime.Unknown
		}
		switch observed.Match(expected) {
		case runtime.Gone:
			continue
		case runtime.Alive:
			return &sessionAgent{process, runtime.Alive}, nil
		}
		if observed.State != runtime.Suspended {
			observed.State = runtime.Unknown
		}
		return &sessionAgent{process, observed.State}, nil
	}
	return nil, nil
}

// awaitUnboundAgent lets such an agent end, and refuses when it does not. It
// reports whether it waited: what was read before is then out of date. again is
// the command to run once the agent has ended.
func (b bindingCLI) awaitUnboundAgent(ctx context.Context, snapshot core.ResumeSnapshot, limit time.Duration, again string, stderr io.Writer) (bool, *output.Failure) {
	agent, failure := b.unboundAgent(ctx, snapshot)
	if agent == nil || failure != nil {
		return false, failure
	}
	name := snapshot.Identity.Name
	// A suspended agent does not end before somebody continues it.
	if agent.state == runtime.Suspended {
		return false, unboundRunning(name, *agent, again)
	}
	notice := fmt.Sprintf("%s's agent still runs in process %d, in a pane that TMT no longer tracks. Waiting for it to end.", name, agent.PID)
	if agent.state == runtime.Unknown {
		notice = fmt.Sprintf("TMT cannot tell yet whether %s's agent in process %d has ended. Checking again.", name, agent.PID)
	}
	if b.awaitEnd(ctx, []core.ProcessIncarnation{agent.ProcessIncarnation}, limit, stderr, notice) < 0 {
		return true, nil
	}
	return true, b.unboundSessionRunning(ctx, snapshot, again)
}

// unboundSessionRunning refuses a start while such an agent may run.
func (b bindingCLI) unboundSessionRunning(ctx context.Context, snapshot core.ResumeSnapshot, again string) *output.Failure {
	agent, failure := b.unboundAgent(ctx, snapshot)
	if agent == nil || failure != nil {
		return failure
	}
	return unboundRunning(snapshot.Identity.Name, *agent, again)
}

func unboundRunning(name core.Name, agent sessionAgent, again string) *output.Failure {
	state := fmt.Sprintf("%s's session still runs in process %d, in a pane that TMT no longer tracks.", name, agent.PID)
	next := fmt.Sprintf("Exit that agent in its pane, or end it with: kill %d", agent.PID)
	switch agent.state {
	case runtime.Suspended:
		state = fmt.Sprintf("%s's session is suspended in process %d, in a pane that TMT no longer tracks.", name, agent.PID)
		next = "Continue that agent in its pane with: fg; then exit it"
	case runtime.Unknown:
		state = fmt.Sprintf("TMT cannot confirm that %s's agent in process %d has ended.", name, agent.PID)
		next = fmt.Sprintf("Look at it with: ps -p %d", agent.PID)
	}
	failure := bindingFailure("RUNTIME_CONFLICT", state+" A second agent on this session could damage the conversation."+noAgentLaunched, 5)
	failure.Suggestion = next + "; then run: " + again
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
