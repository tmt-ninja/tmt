package cli

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// settleLaunchLimit is how long a start lets the launcher of an agent that
// ended write that end. The launcher cannot start another agent, so a start
// goes on without it.
const settleLaunchLimit = 3 * time.Second

// endedAgent answers the member's recorded agent once its process is proven
// gone. A new conversation may then replace that agent's binding, also when its
// pane is still open. It refuses while the agent runs, while that is not known,
// and while another command starts the member. A binding without a recorded
// agent answers nil.
func (b bindingCLI) endedAgent(ctx context.Context, snapshot core.ResumeSnapshot) (*replacedAgent, *output.Failure) {
	prior := snapshot.PriorBinding
	if prior == nil || prior.Session.Runtime == nil {
		return nil, nil
	}
	if failure := preflightResume(ctx, b.process, snapshot); failure != nil {
		return nil, b.alreadyRunning(failure, snapshot)
	}
	starting, other := b.startedElsewhere(ctx, identitySelection{explicit: new(string(snapshot.Identity.ID))})
	if other != nil {
		return nil, other
	}
	if owner := prior.Session.LaunchOwner; owner != nil && owner.PID != uint64(os.Getpid()) {
		settled, cancel := context.WithTimeout(ctx, settleLaunchLimit)
		defer cancel()
		for !b.processGone(settled, *owner) && settled.Err() == nil {
			select {
			case <-settled.Done():
			case <-time.After(endingAgentPoll):
			}
		}
	}
	return &replacedAgent{binding: prior.ID, agent: prior.Session.Runtime, starting: starting}, nil
}

// reachCommand goes to the pane where the member is now, from where this
// command runs: focus needs a client of the same tmux server.
func (b bindingCLI) reachCommand(name core.Name, binding core.Binding) string {
	word := core.CommandWord(string(name))
	switch binding.Server.Host {
	case "pty":
		return flavor.Binary + " attach -- " + word
	case "tmux":
		here, _ := b.lookup("TMUX")
		if socket, _, _ := strings.Cut(here, ","); socket == binding.Server.Socket {
			break
		}
		command := "tmux -S " + core.CommandWord(binding.Server.Socket) + " attach -t " + core.CommandWord(binding.PaneID)
		if here != "" {
			// tmux refuses to attach inside another server.
			command = "TMUX= " + command
		}
		return command
	}
	return flavor.Binary + " focus -- " + word
}

// resumeCommand starts an ended member again, whatever ended it.
func resumeCommand(name core.Name) string {
	return flavor.Binary + " resume -- " + core.CommandWord(string(name))
}

// unrecordedAgent completes a refusal for a member whose pane is open and has
// no recorded agent: what runs there is not known, so its pane is the place to
// look and to resume.
func (b bindingCLI) unrecordedAgent(failure *output.Failure, snapshot core.ResumeSnapshot) *output.Failure {
	prior := snapshot.PriorBinding
	if failure.Code != "NAME_ALREADY_ACTIVE" || failure.Suggestion != "" || prior == nil {
		return failure
	}
	return bindingFailure(failure.Code, fmt.Sprintf(
		"%s belongs to the open %s pane %s, and TMT does not know what runs there. No new agent was launched. Go to it and resume there: %s",
		snapshot.Identity.Name, prior.Server.Host, prior.PaneID, b.reachCommand(snapshot.Identity.Name, *prior)), failure.Status)
}
