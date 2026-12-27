package cli

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/api"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func agentOf(binding core.Binding) *api.IdentityAgent {
	agent := &api.IdentityAgent{BindingID: binding.ID, Host: binding.Server.Host, Pane: binding.PaneID}
	if binding.Session.Runtime != nil {
		agent.Process, agent.ProcessStart = uint64(binding.Session.Runtime.PID), binding.Session.Runtime.StartIdentity
	}
	return agent
}

func removeAnywayAPI(ctx context.Context, binder bindingCLI, identity core.Identity,
	asked api.IdentityAnyway, result *identityActionResult,
) (any, *api.Fault) {
	agent, failure := binder.removeAnyway(ctx, identity, asked)
	if failure != nil {
		return nil, &api.Fault{Code: failure.Code, Message: failure.Message, Agent: agent}
	}
	result.Outcome, result.StillListed = "removed", takeOut(ctx, binder.root, identity.ID, identity.Name)
	result.TerminalsLeft = binder.extraTerminals(ctx, identity.ID, asked.Close)
	if !asked.Close {
		result.Agent = agent
	}
	return result, nil
}

// removeAnyway takes out a member whose agent is not proven ended, after a
// person said so about exactly this agent. It signals no process: only with
// Close does the member's own supervisor end what it started. The member stays
// out, for a start that comes late finds no identity and no restore lists it.
// A refusal names the agent that a person can be asked about again.
func (b bindingCLI) removeAnyway(ctx context.Context, identity core.Identity, asked api.IdentityAnyway) (*api.IdentityAgent, *output.Failure) {
	refused := func(err error) *output.Failure {
		var failure *output.Failure
		if errors.As(err, &failure) {
			return failure
		}
		return bindingFailure("IDENTITY_ERROR", "Could not access member state.", 1)
	}
	var binding *core.Binding
	if err := b.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		binding, err = b.askedAbout(ctx, tx, identity, asked)
		return err
	}); err != nil {
		return nil, refused(err)
	}
	agent := agentOf(*binding)
	if asked.Close && (binding.Server.Host != "pty" || pty.CloseRemovedMember(ctx, b.root, *binding) != nil) {
		return agent, bindingFailure("AGENT_RUNNING", fmt.Sprintf("%s's terminal did not close. Nothing was removed.", identity.Name), 5)
	}
	if err := b.retireAsked(ctx, identity, asked); err != nil {
		return nil, refused(err)
	}
	if !asked.Close {
		// The pane is nobody's now. A host that does not answer keeps its mark,
		// which names no member any more.
		_, _ = b.clearHostMarker(ctx, *binding, identity)
	}
	return agent, nil
}

// extraTerminals are the member's extra terminals that still run after an
// anyway. It ends them only when the person had the member's own terminal closed.
func (b bindingCLI) extraTerminals(ctx context.Context, id core.IdentityID, closed bool) []string {
	if closed {
		return pty.CloseOwnedAuxiliaries(ctx, b.root, id)
	}
	var left []string
	for _, terminal := range pty.ListAuxiliary(ctx, b.root, []core.IdentityID{id})[id] {
		left = append(left, terminal.ID)
	}
	return left
}

// askedAbout is the member's binding while it still has the agent of the
// question and nobody starts another one.
func (b bindingCLI) askedAbout(ctx context.Context, tx ports.StoreTx, identity core.Identity, asked api.IdentityAnyway) (*core.Binding, error) {
	binding, err := tx.Bindings().FindByIdentity(identity.ID)
	if err != nil {
		return nil, err
	}
	if binding == nil || !agentOf(*binding).Same(api.IdentityAgent{BindingID: asked.BindingID, Process: asked.Process, ProcessStart: asked.ProcessStart}) {
		return nil, bindingFailure("IDENTITY_CONFLICT", fmt.Sprintf("%s got another agent or terminal meanwhile. Nothing was removed.", identity.Name), 5)
	}
	starting, err := tx.Bindings().FindStartingLaunch(binding.ID, b.now())
	if err != nil {
		return nil, err
	}
	operation, err := readOperation(tx, identity.ID)
	if err != nil {
		return nil, err
	}
	if processAlive(ctx, starting) || operation != nil && operation.Working() && processAlive(ctx, operation.Worker) {
		return nil, bindingFailure("MEMBER_STARTING", fmt.Sprintf("%s is being started. Nothing was removed; delete it once the start has ended.", identity.Name), 5)
	}
	return binding, nil
}

// retireAsked takes the member out while it is still the one of the question.
// Once its terminal has closed (asked.Close), any command that lists members
// drops the lost binding, and a temporary member with it: that is the end of the
// same agent, not a change.
func (b bindingCLI) retireAsked(ctx context.Context, identity core.Identity, asked api.IdentityAnyway) error {
	return b.store.Write(ctx, func(tx ports.StoreTx) error {
		var binding *core.Binding
		if asked.Close {
			current, err := tx.Identities().FindByID(identity.ID)
			if err != nil || current == nil {
				return err
			}
			if binding, err = tx.Bindings().FindByIdentity(identity.ID); err != nil {
				return err
			}
		}
		if !asked.Close || binding != nil {
			var err error
			if binding, err = b.askedAbout(ctx, tx, identity, asked); err != nil {
				return err
			}
		}
		changed, err := tx.Identities().Retire(identity, binding, true, b.now())
		if err == nil && !changed {
			err = bindingFailure("IDENTITY_CONFLICT", fmt.Sprintf("%s changed meanwhile. Nothing was removed.", identity.Name), 5)
		}
		return err
	})
}

// agentPlace is where a person finds the agent.
func agentPlace(agent *api.IdentityAgent) string {
	place := agent.Host + " pane " + agent.Pane
	if agent.Host == "pty" {
		place = "its terminal"
	}
	if agent.Process != 0 {
		place += fmt.Sprintf(" (process %d)", agent.Process)
	}
	return place
}

// askAnyway asks the person at the terminal about a member that an ordinary rm
// refused, and removes it when they say yes. Anyone else gets the refusal with
// the command for the person.
func (b bindingCLI) askAnyway(ctx context.Context, identity core.Identity, binding core.Binding, refusal *output.Failure) (*api.IdentityAgent, *output.Failure) {
	agent := agentOf(binding)
	answer := notAsked
	if b.ask != nil {
		answer = b.ask(fmt.Sprintf("%s Its agent may still run in %s. Delete %s anyway? That stops nothing.", refusal.Message, agentPlace(agent), identity.Name))
	}
	switch answer {
	case saidYes:
		return b.removeAnyway(ctx, identity, api.IdentityAnyway{BindingID: agent.BindingID, Process: agent.Process, ProcessStart: agent.ProcessStart})
	case notAsked:
		refusal.Suggestion = fmt.Sprintf("The user can decide on their own terminal with: %s rm --force -- %s", flavor.Binary, core.CommandWord(string(identity.Name)))
	}
	return nil, refusal
}

// shellLeft is what a remove finds in the terminal of an ended member.
type shellLeft struct {
	// programs run in the shell that a person has there; seen is what a yes
	// about them covers.
	programs, seen []string
	// unproven: nothing shows that the terminal is still this member's. The
	// remove leaves it open and says so.
	unproven bool
}

// shellPrograms reads it. A remove closes that terminal only when it is active.
func (b bindingCLI) shellPrograms(ctx context.Context, identity core.Identity, binding core.Binding, active bool) (shellLeft, error) {
	programs, seen, err := keptShellPrograms(ctx, b.root, identity, binding)
	if !active && errors.Is(err, pty.ErrTerminalUnverified) {
		return shellLeft{unproven: true}, nil
	}
	return shellLeft{programs: programs, seen: seen}, err
}

func terminalStaysOpen(name core.Name) string {
	return fmt.Sprintf("Its terminal stays open: TMT cannot prove that it is still %s's.", name)
}

// silentShell refuses to leave a person's programs behind without a word: the
// terminal does not answer, so a remove can neither end nor keep them.
func silentShell(name core.Name, programs []string) *output.Failure {
	return bindingFailure("AGENT_RUNNING", fmt.Sprintf("%s runs in %s's shell, and its terminal does not answer. Nothing was removed.",
		strings.Join(programs, ", "), name), 5)
}

// stillRuns is what a person has to know after a remove that stopped nothing.
func stillRuns(agent *api.IdentityAgent, programs []string) string {
	if len(programs) != 0 {
		return strings.Join(programs, ", ") + " may still run in its terminal"
	}
	return "Its agent may still run in " + agentPlace(agent)
}

// askShellPrograms asks once about those programs. They end with a terminal that
// answers. Behind one that does not they go on, and nobody knows what runs when
// it could not be read: then the remove is an anyway, which it carries out and
// answers with agent.
func (b bindingCLI) askShellPrograms(ctx context.Context, identity core.Identity, binding core.Binding, active bool) (agent *api.IdentityAgent, left shellLeft, refusal *output.Failure) {
	yes := &stopAPIFence{}
	check := func() *output.Failure {
		var err error
		if left, err = b.shellPrograms(ctx, identity, binding, active); !active && len(left.programs) != 0 {
			return silentShell(identity.Name, left.programs)
		}
		return yes.mayEnd(identity.Name, left.programs, left.seen, err)
	}
	if refusal = check(); refusal == nil {
		return nil, left, nil
	}
	ends := active && len(left.programs) != 0
	answer, question := notAsked, shellQuestion(left.programs, identity.Name)
	if !ends {
		question = fmt.Sprintf("%s Delete %s anyway? That stops nothing.", refusal.Message, identity.Name)
	}
	if b.ask != nil {
		answer = b.ask(question)
	}
	switch {
	case answer == saidYes && ends:
		refusal = check()
	case answer == saidYes:
		known := agentOf(binding)
		agent, refusal = b.removeAnyway(ctx, identity, api.IdentityAnyway{BindingID: known.BindingID, Process: known.Process, ProcessStart: known.ProcessStart})
		if len(left.programs) == 0 {
			left.programs = []string{"Its programs"} // What they are could not be read.
		}
	case answer == notAsked:
		refusal.Suggestion = fmt.Sprintf("The user can decide on their own terminal with: %s rm --force -- %s", flavor.Binary, core.CommandWord(string(identity.Name)))
	}
	return agent, left, refusal
}

func shellQuestion(programs []string, name core.Name) string {
	return fmt.Sprintf("%s runs in %s's shell and will end. End it?", strings.Join(programs, ", "), name)
}

const removalKeeps = "Its role and preamble go; its notes and messages stay."

// agentRuns reports whether the recorded agent is proven to run. One that is
// paused or cannot be read is checkRemovable's to refuse.
func (b bindingCLI) agentRuns(ctx context.Context, binding core.Binding) bool {
	return b.agentState(ctx, binding) == runtime.Alive
}

func (b bindingCLI) agentState(ctx context.Context, binding core.Binding) runtime.State {
	recorded := binding.Session.Runtime
	if b.process == nil || recorded == nil || recorded.PID == 0 || recorded.PID > math.MaxInt32 {
		return runtime.Unknown
	}
	pid := int(recorded.PID)
	observed, err := b.process(ctx, pid)
	if err != nil {
		return runtime.Unknown
	}
	return observed.Match(runtime.Incarnation{PID: pid, Start: recorded.StartIdentity})
}

// settleEnded is for a remove right after an agent ended by itself.
func (b bindingCLI) settleEnded(ctx context.Context, root home.Root, binding core.Binding) {
	if binding.Server.Host == "pty" && b.agentState(ctx, binding) == runtime.Gone {
		settleEndedReport(ctx, root, binding)
	}
}

// askToStop asks a person once whether an agent that runs may be stopped and its
// member deleted. The answer is the entry after that stop, without an identity if
// somebody retired the member by then. Without a person nothing is asked, and the
// entry is answered as it was: the remove then refuses as ever. When the stop fails, the person can still delete anyway;
// agent is what then may go on.
func (b bindingCLI) askToStop(ctx context.Context, entry bindingEntry) (after bindingEntry, stopped bool, agent *api.IdentityAgent, refusal *output.Failure) {
	identity, binding := *entry.identity, *entry.binding
	turn := ""
	if view, err := readRestartView(ctx, b.store, identity.ID); err == nil && view != nil && view.working() {
		turn = " It is in the middle of a turn."
	}
	switch b.ask(fmt.Sprintf("%s's agent is still running.%s Stop it and delete %s? %s", identity.Name, turn, identity.Name, removalKeeps)) {
	case notAsked:
		return entry, false, nil, nil
	case saidNo:
		return entry, false, nil, bindingFailure("AGENT_RUNNING", fmt.Sprintf("%s still runs. Nothing was stopped or removed.", identity.Name), 5)
	}
	failure := b.stop(ctx, b, identity, binding)
	after, err := b.findEntry(ctx, string(identity.ID))
	if err == nil && after.identity == nil && b.agentState(ctx, binding) == runtime.Gone {
		return after, true, nil, nil // A stop that lost its member on the way did its work.
	}
	if failure != nil {
		if failure.Code == "IDENTITY_CONFLICT" {
			failure.Message += " Nothing was removed."
			return entry, false, nil, failure
		}
		agent, refusal = b.askAnyway(ctx, identity, binding, bindingFailure("AGENT_RUNNING",
			fmt.Sprintf("%s %s is not deleted.", failure.Message, identity.Name), 5))
		return entry, false, agent, refusal
	}
	if err != nil {
		return entry, true, nil, bindingRejected(err)
	}
	return after, true, nil, nil
}

// askToRemove asks a person once instead of asking for --force, which a script
// or an agent still needs.
func (b bindingCLI) askToRemove(identity core.Identity) *output.Failure {
	answer := notAsked
	if b.ask != nil {
		answer = b.ask(fmt.Sprintf("Delete %s? %s", identity.Name, removalKeeps))
	}
	switch answer {
	case saidYes:
		return nil
	case saidNo:
		return bindingFailure("CONFIRMATION_REQUIRED", fmt.Sprintf("%s was not deleted.", identity.Name), 5)
	}
	return removalNeedsForce()
}

func removalNeedsForce() *output.Failure {
	return bindingFailure("CONFIRMATION_REQUIRED", "Saved identity removal requires --force. Its role and preamble will be removed; exchanges are retained.", 5)
}

// stopToRemove is the stop of `tmt stop`, for exactly the agent of the question.
func (app application) stopToRemove(ctx context.Context, b bindingCLI, identity core.Identity, binding core.Binding) *output.Failure {
	app.store = b.store
	var resume *core.ResumeSnapshot
	if err := b.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		resume, err = tx.Bindings().ReadResume(identity.ID)
		return err
	}); err != nil {
		return bindingFailure("IDENTITY_ERROR", "Could not access member state.", 1)
	}
	stop := func(choice stopChoice) (output.Report, *stopAPIFence) {
		return app.verifiedStop(ctx, b.root, b, false, identity, &binding, resume, nil, nil, choice)
	}
	report, fence := stop(stopChoice{})
	if fence != nil && len(fence.programs) != 0 && b.ask(shellQuestion(fence.programs, identity.Name)) == saidYes {
		report, _ = stop(stopChoice{seen: fence.seen})
	}
	failure, _ := report.(*output.Failure)
	return failure
}
