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
		if failure != nil || snapshot == nil || snapshot.Selected == nil || snapshot.PriorBinding == nil {
			return snapshot, failure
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
			return nil, failure
		}
		ended, waited := b.awaitEndingAgent(ctx, *snapshot, endingAgentLimit, stderr)
		if waited != nil {
			return nil, waited
		}
		if !ended {
			return nil, alreadyRunning(failure, *snapshot)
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
	_ = warn(stderr, fmt.Sprintf("%s's old pane is gone and its previous agent is still ending. Waiting for it.", name))
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for i, process := range waiting {
		for !b.processGone(ctx, process) {
			timer := time.NewTimer(endingAgentPoll)
			select {
			case <-timer.C:
				continue
			case <-ctx.Done():
				timer.Stop()
			}
			what := "previous agent"
			if i > 0 {
				what = "previous agent's launcher"
			}
			failure := bindingFailure("RUNTIME_CONFLICT", fmt.Sprintf(
				"%s was not started and nothing was changed: its pane is gone, but its %s still runs in process %d. A second agent on the same session could damage the conversation.",
				name, what, process.PID), 5)
			failure.Suggestion = fmt.Sprintf("End it with: kill %d; then run: %s resume -- %s",
				process.PID, flavor.Binary, core.CommandWord(string(name)))
			return false, failure
		}
	}
	return true, nil
}

func (b bindingCLI) processGone(ctx context.Context, recorded core.ProcessIncarnation) bool {
	if recorded.PID == 0 || recorded.PID > math.MaxInt32 {
		return false
	}
	expected := runtime.Incarnation{PID: int(recorded.PID), Start: recorded.StartIdentity}
	observed, err := b.process(ctx, expected.PID)
	return err == nil && observed.Match(expected) == runtime.Gone
}
