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
	"github.com/tmt-ninja/tmt/go/internal/ports"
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

// nameActive refuses a name whose member has another pane, and says where. here
// is set when the refused command is for the caller's own pane: then the member
// can move there, if TMT remembers its conversation.
func (b bindingCLI) nameActive(ctx context.Context, identity core.Identity, binding core.Binding, here bool) *output.Failure {
	place := binding.Server.Host + " pane " + binding.PaneID
	if binding.Server.Host == "pty" {
		place = "its built-in terminal"
	}
	failure := bindingFailure("NAME_ALREADY_ACTIVE", fmt.Sprintf("%s is already active in %s. Nothing was started or changed.", identity.Name, place), 5)
	failure.Suggestion = "Go to it with: " + b.reachCommand(identity.Name, binding)
	if here && b.remembers(ctx, identity.ID) {
		failure.Suggestion += ". To move it here instead: " + flavor.Binary + " resume --move -- " + core.CommandWord(string(identity.Name))
	}
	return failure
}

func (b bindingCLI) remembers(ctx context.Context, id core.IdentityID) bool {
	var resume *core.ResumeSnapshot
	err := b.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		resume, err = tx.Bindings().ReadResume(id)
		return err
	})
	return err == nil && resume != nil && resume.Selected != nil
}

// nameUnproven refuses a start in a new terminal while the old one may still
// have the member.
func (b bindingCLI) nameUnproven(ctx context.Context, identity core.Identity, binding core.Binding, state core.BindingEvidence) *output.Failure {
	if state == core.BindingActive {
		return b.nameActive(ctx, identity, binding, true)
	}
	failure := bindingFailure("NAME_ALREADY_ACTIVE", fmt.Sprintf(
		"%s may still run in %s pane %s, and TMT could not check that pane. No agent was launched.", identity.Name, binding.Server.Host, binding.PaneID), 5)
	failure.Suggestion = "Look there with: " + b.reachCommand(identity.Name, binding)
	return failure
}

// nearName is the one member whose name is close to a name that nobody has. Two
// close ones, or the name of a member itself, answer nothing.
func (b bindingCLI) nearName(ctx context.Context, name string) core.Name {
	var near core.Name
	found := 0
	if err := b.store.Read(ctx, func(tx ports.StoreTx) error {
		known, err := core.ResolveIdentity(tx.Identities(), name)
		if err != nil || known != nil {
			return err
		}
		identities, err := tx.Identities().List()
		for _, identity := range identities {
			if jaroSimilarity([]rune(strings.ToLower(name)), []rune(identity.CanonicalName)) > 0.8 {
				near = identity.Name
				found++
			}
		}
		return err
	}); err != nil || found != 1 {
		return ""
	}
	return near
}
