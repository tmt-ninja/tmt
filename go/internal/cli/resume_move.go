package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"io"
	"math"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/adapters/verifiedstop"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// runResumeMove is native run.rs for resume --move of the remembered session
// into the caller's pane: select_command (a move skips the presence probe),
// the resume settings and channel, move_session::move_binding, then the bind
// and launch. Every refusal goes through move_session::launch_failure with
// what the move had done.
// moveTarget is where a move or switch binds (move_session.rs: the host and
// its pane): the caller's tmux pane, or the built-in member it runs in. One
// probe serves every destination check, and bind is that host's bind.
type moveTarget struct {
	socket, pane string
	probe        func(context.Context) (core.ServerEvidence, *core.PaneObservation, error)
	bind         func(context.Context, bindingSelection) (bindingEntry, *output.Failure)
	// builtin is the built-in host.
	builtin bool
}

func (b bindingCLI) tmuxMoveTarget(claim callerClaim) moveTarget {
	// A tmux server that TMT has not used yet has no ID, and no probe of it
	// reads as live. The first probe, which runs before the stop, gives it one.
	identified := false
	return moveTarget{socket: claim.pane.Server, pane: claim.pane.PaneID,
		probe: func(ctx context.Context) (core.ServerEvidence, *core.PaneObservation, error) {
			if b.host == nil {
				return core.ServerEvidence{}, nil, errDestinationUnavailable
			}
			if !identified {
				if _, err := b.host.EnsureServerID(ctx, claim.pane.Server); err != nil {
					return core.ServerEvidence{}, nil, err
				}
				identified = true
			}
			probe, err := b.host.ProbeBinding(ctx, claim.pane)
			if err != nil {
				return core.ServerEvidence{}, nil, err
			}
			return probe.Server, bindingPane(probe, claim.pane), nil
		},
		bind: func(ctx context.Context, selected bindingSelection) (bindingEntry, *output.Failure) {
			return b.bind(ctx, claim.pane, claim, selected)
		}}
}

// memberMoveTarget is the built-in member the caller runs in, re-observed
// on every probe (native host/pty.rs snapshot of the member pane).
func (b bindingCLI) memberMoveTarget(root home.Root, member pty.MemberCallerEvidence) moveTarget {
	// The registry's server ID is resolved once, by the first probe, which
	// runs before the stop's writer; the recheck inside it reuses the ID.
	var server *core.ServerEvidence
	return moveTarget{socket: member.Socket, pane: member.PaneID, builtin: true,
		probe: func(ctx context.Context) (core.ServerEvidence, *core.PaneObservation, error) {
			fresh, err := pty.ObserveMemberCaller(ctx, root, member.PaneID, member.Socket, os.Getpid())
			if err != nil || fresh == nil || fresh.Supervisor != member.Supervisor {
				return core.ServerEvidence{}, nil, errDestinationUnavailable
			}
			if server == nil {
				resolved, failure := b.ptyServer(ctx, *fresh)
				if failure != nil {
					return core.ServerEvidence{}, nil, errDestinationUnavailable
				}
				server = &resolved
			}
			return *server, &core.PaneObservation{ID: fresh.PaneID, PID: fresh.Program.PID,
				Incarnation: &fresh.Program.StartIdentity, Marker: fresh.Marker}, nil
		},
		bind: func(ctx context.Context, selected bindingSelection) (bindingEntry, *output.Failure) {
			return b.bindPTY(ctx, root, member, selected)
		}}
}

var errDestinationUnavailable = errors.New("the destination pane is unavailable")

// builtinDriverRefusal refuses an agent that TMT cannot resume by itself in the
// built-in terminal, where no shell of a person can start it.
func (t moveTarget) builtinDriverRefusal(driver core.DriverName) *output.Failure {
	if t.builtin && !driver.HasNativeResumeRuntime() {
		failure := bindingFailure("RUNTIME_CONFLICT",
			fmt.Sprintf("TMT cannot resume %s, so the built-in terminal cannot start it. Nothing was changed.", driver), 5)
		failure.Suggestion = "Open a tmux, Herdr or Rex pane and run the same command there."
		return failure
	}
	return nil
}

// ended are the rows of a plain resume that found the member's agent ended, or
// nil for --move. A plain resume takes over only that agent's binding: an agent
// that another command started since is never stopped.
func (app application) runResumeMove(ctx context.Context, root home.Root, inv invocation, bindings bindingCLI,
	store ports.Store, selection identitySelection, target moveTarget, ended *core.ResumeSnapshot, closeStore func() error, stdout, stderr io.Writer,
) int {
	var name string
	if len(inv.operands) > 0 {
		name = inv.operands[0]
	}
	effect := effectNotLaunched
	fail := func(report *output.Failure) int {
		return app.refuseLaunch(stdout, stderr, moveLaunchFailure(report, name, effect))
	}
	var snapshot *core.ResumeSnapshot
	var checked *core.Binding
	// lost answers for a start that came first, else for the failure itself.
	lost := func(failure *output.Failure) int {
		if other := bindings.startedInstead(ctx, snapshot.Identity.ID, checked); other != nil {
			if effect == effectOldStopped {
				other.Message = "The old agent was stopped. " + other.Message
			}
			return app.refuseLaunch(stdout, stderr, other)
		}
		return fail(failure)
	}
	for waited := true; waited; {
		var failure *output.Failure
		if snapshot, failure = readResumeSnapshot(ctx, store, selection, false); failure != nil {
			return fail(failure)
		}
		name = string(snapshot.Identity.Name)
		checked = snapshot.PriorBinding
		if ended != nil {
			checked = ended.PriorBinding
		}
		if ended != nil && (checked == nil || !sameMovedAttachment(snapshot.PriorBinding, *checked)) {
			return lost(resumeConflict())
		}
		if failure = moveSelectFailure(snapshot); failure != nil {
			return fail(failure)
		}
		if waited, failure = bindings.awaitUnboundAgent(ctx, *snapshot, endingAgentLimit, resumeCommand(snapshot.Identity.Name), stderr); failure != nil {
			return fail(failure)
		}
	}
	if failure := target.builtinDriverRefusal(snapshot.Selected.Driver); failure != nil {
		return fail(failure)
	}
	selected, failure := resolveResumePlan(root, snapshot, requestedChannelMode(inv))
	if failure != nil {
		return fail(failure)
	}
	if app.launch == nil {
		return fail(switchLaunchUnavailable())
	}
	options, failure := app.checkResumeOptions(ctx, root, store, inv, snapshot, snapshot.Selected.Driver, inBuiltIn(app), stderr)
	if failure != nil {
		return fail(failure)
	}
	plan, failure := prepareExactResume(ctx, root, inv, snapshot, selected, stderr, app.providers, options)
	if failure != nil {
		return fail(failure)
	}
	plan.closeStore = closeStore
	confirm := func(old core.ResumeSnapshot) (bool, *output.Failure) {
		return app.confirmMove(ctx, root, store, inv, old, stderr)
	}
	moving, failure := app.moveBinding(ctx, bindings, store, target, *snapshot, &effect, nil, confirm)
	if failure != nil {
		return lost(failure)
	}
	// The binding may have gone since the first look, and its agent run on.
	if failure := bindings.unboundSessionRunning(ctx, *snapshot, resumeCommand(snapshot.Identity.Name)); failure != nil {
		return fail(failure)
	}
	// No old binding: the ordinary bind (run.rs:486-494).
	unresumed := plan.binding
	unresumed.resume, unresumed.moving = nil, moving
	entry, failure := target.bind(ctx, unresumed)
	if failure != nil {
		return lost(resumeOutputFailure(failure))
	}
	if entry.binding == nil {
		return fail(resumeConflict())
	}
	// run.rs:496-498: a move is bound here from now on.
	effect = effectBoundHere
	// The stopped launcher may settle its exit while the move binds; the
	// resume is fenced again on the exact remembered session.
	current, failure := readResumeSnapshot(ctx, store, identitySelection{explicit: new(string(snapshot.Identity.ID))}, false)
	if failure != nil {
		return fail(failure)
	}
	if current.Selected == nil || current.Selected.Driver != snapshot.Selected.Driver ||
		current.Selected.ProviderSession != snapshot.Selected.ProviderSession {
		return fail(moveRefusal("IDENTITY_CONFLICT", "The old binding or remembered session changed after the stop."))
	}
	plan.binding.resume, plan.resume.Fence = current, current.Fence
	plan.launchFailure = func(failure *output.Failure, spawned bool) *output.Failure {
		if spawned {
			return moveLaunchFailure(failure, name, effectLaunched)
		}
		if other := bindings.startedInstead(ctx, entry.identity.ID, entry.binding); other != nil {
			return other
		}
		return moveLaunchFailure(failure, name, effectBoundHere)
	}
	return app.launch(ctx, root, store, entry, plan, stdout, stderr)
}

// moveSelectFailure refuses a move of a member without a remembered session.
func moveSelectFailure(snapshot *core.ResumeSnapshot) *output.Failure {
	if snapshot.Selected != nil {
		return nil
	}
	name := string(snapshot.Identity.Name)
	return resumeOutputFailure(&core.RequestFailure{Code: "RESUME_UNAVAILABLE", Status: 1, Reason: "no_remembered_session",
		Message: fmt.Sprintf("%s has no remembered session to resume. Start fresh with: tmt run %s", name, name)})
}

// moveRefusal is native binding_error::refusal.
func moveRefusal(code, reason string) *output.Failure {
	status := 1
	if code == "RUNTIME_CONFLICT" || code == "IDENTITY_CONFLICT" {
		status = 5
	}
	return bindingFailure(code, reason, status)
}

// moveBinding is native move_session::move_binding without a handoff
// (move_session.rs:86-325): it proves and stops the old agent, then returns
// the stopped incarnation the bind may replace, or nil when the identity has
// no binding (an ordinary bind). confirm may refuse the stop of a running agent,
// and says whether it asked a person about it.
func (app application) moveBinding(ctx context.Context, bindings bindingCLI, store ports.Store, target moveTarget,
	captured core.ResumeSnapshot, effect *launchEffect, handoff func(core.Binding) *output.Failure,
	confirm func(core.ResumeSnapshot) (asked bool, _ *output.Failure),
) (*replacedAgent, *output.Failure) {
	refreshed, failure := readResumeSnapshot(ctx, store, identitySelection{explicit: new(string(captured.Identity.ID))}, false)
	if failure != nil {
		return nil, failure
	}
	if !captured.SameConversation(*refreshed) {
		return nil, moveRefusal("IDENTITY_CONFLICT", "The session preferences changed before moving.")
	}
	old := refreshed.PriorBinding
	if old == nil {
		return nil, nil
	}
	if captured.PriorBinding == nil || !sameMovedAttachment(old, *captured.PriorBinding) {
		return nil, moveRefusal("IDENTITY_CONFLICT", "The old binding changed before moving, so nothing was stopped.")
	}
	starting, other := bindings.startedElsewhere(ctx, identitySelection{explicit: new(string(captured.Identity.ID))})
	if other != nil {
		return nil, other
	}
	server, pane, err := target.probe(ctx)
	if err != nil || pane == nil {
		return nil, moveRefusal("RUNTIME_CONFLICT", "The destination pane is unavailable.")
	}
	if old.Server.Host == server.Host && old.Server.Socket == server.Socket && old.PaneID == pane.ID {
		return nil, moveRefusal("RUNTIME_CONFLICT", "The identity is already bound to this pane; use ordinary resume here.")
	}
	if pane.Marker != nil {
		return nil, moveRefusal("RUNTIME_CONFLICT", "This pane already belongs to another member. Nothing was changed. Run the command in another pane.")
	}
	if pane.Incarnation == nil {
		return nil, moveRefusal("RUNTIME_CONFLICT", "The destination process could not be verified.")
	}
	destination := *pane
	source, failure := proveMoveSource(ctx, bindings, *refreshed, *old)
	if failure != nil {
		return nil, failure
	}
	if source.alive && handoff != nil {
		if failure := handoff(*old); failure != nil {
			return nil, failure
		}
		// The request may admit prompt or Stop observations: recapture and
		// re-prove everything after it, without ever asking twice.
		after, failure := readResumeSnapshot(ctx, store, identitySelection{explicit: new(string(captured.Identity.ID))}, false)
		if failure != nil {
			return nil, failure
		}
		current := after.PriorBinding
		if current == nil || current.ID != old.ID || !reflect.DeepEqual(current.Session.Runtime, old.Session.Runtime) ||
			!reflect.DeepEqual(current.Session.ProviderSessionID, old.Session.ProviderSessionID) ||
			!reflect.DeepEqual(current.Session.LaunchOwner, old.Session.LaunchOwner) {
			return nil, moveRefusal("IDENTITY_CONFLICT", "The old attachment changed during handoff; no stop was requested.")
		}
		return app.moveBinding(ctx, bindings, store, target, *after, effect, nil, nil)
	}
	if source.alive && confirm != nil {
		asked, failure := confirm(*refreshed)
		if failure != nil {
			return nil, failure
		}
		if asked {
			// The answer took its time: prove everything again.
			return app.moveBinding(ctx, bindings, store, target, captured, effect, nil, nil)
		}
	}
	if failure := requestMoveStop(ctx, bindings, store, *refreshed, source, target, server, destination); failure != nil {
		return nil, failure
	}
	if source.alive {
		*effect = effectOldStopped
	}
	after, failure := readResumeSnapshot(ctx, store, identitySelection{explicit: new(string(captured.Identity.ID))}, false)
	if failure != nil {
		return nil, failure
	}
	if !sameMovedAttachment(after.PriorBinding, *old) || !sameMovedSession(after, *refreshed) {
		return nil, moveRefusal("IDENTITY_CONFLICT", "The old binding or remembered session changed after the stop.")
	}
	return &replacedAgent{binding: old.ID, agent: old.Session.Runtime, starting: starting}, nil
}

// moveByHand refuses a stop that TMT cannot prove, and names the steps that a
// person can take instead: without a binding, a resume starts the session here.
func moveByHand(code string, snapshot core.ResumeSnapshot, old core.Binding, reason string) *output.Failure {
	failure := moveRefusal(code, fmt.Sprintf(reason, snapshot.Identity.Name, old.PaneID))
	failure.Suggestion = fmt.Sprintf("Exit the agent in that pane and run there: %s unbind; then run here: %s resume -- %s",
		flavor.Binary, flavor.Binary, core.CommandWord(string(snapshot.Identity.Name)))
	return failure
}

// movePaneWithoutMark refuses a stop in a pane that runs on without the member's
// mark. A pane without any mark is settled by a command in that pane; with the
// mark of another member it is no longer this one's, which `tmt ls` records.
func movePaneWithoutMark(identity core.Identity, old core.Binding, probe core.EndpointProbe) *output.Failure {
	for _, pane := range probe.Panes {
		if pane.ID == old.PaneID && pane.Marker != nil {
			failure := moveRefusal("RUNTIME_CONFLICT", fmt.Sprintf(
				"The %s pane %s, recorded for %s, now carries the mark of another member, '%s', so no agent was stopped there.",
				old.Server.Host, old.PaneID, identity.Name, pane.Marker.Name))
			failure.Suggestion = fmt.Sprintf("Clear the old record with: %s ls; then run: %s", flavor.Binary, resumeCommand(identity.Name))
			return failure
		}
	}
	failure := moveRefusal("RUNTIME_CONFLICT", fmt.Sprintf(
		"The %s pane %s lost the mark that shows it is %s's, so its agent was not stopped.", old.Server.Host, old.PaneID, identity.Name))
	failure.Suggestion = contestedNextStep(identity, old) + ". Then run here: " + resumeCommand(identity.Name)
	return failure
}

// moveWithoutSession answers for an agent that runs, but not provably with the
// remembered session: it is not stopped, since that session would start instead.
func (b bindingCLI) moveWithoutSession(name core.Name, old core.Binding) *output.Failure {
	reason := "runs another session than the one that TMT remembers"
	next := ""
	if old.Session.ProviderSessionID == nil {
		reason, next = "has not reported its session yet", "; it can be moved after its first turn"
	}
	failure := bindingFailure("ALREADY_RUNNING", fmt.Sprintf(
		"%s is already running in %s pane %s and %s, so it was not stopped.", name, old.Server.Host, old.PaneID, reason), 5)
	failure.Suggestion = "Go to it with: " + b.reachCommand(name, old) + next
	return failure
}

// moveSource is native verified_stop::Source: the exact recorded agent and
// what a fresh observation of it and its binding showed.
type moveSource struct {
	old      core.Binding
	expected runtime.Incarnation
	alive    bool
	evidence core.BindingEvidence
}

// probeMoveSource observes the old binding on its own host. A probe that
// answers nothing leaves the ownership unverified, which refuses the move.
func (b bindingCLI) probeMoveSource(ctx context.Context, old core.Binding) (core.EndpointProbe, error) {
	if old.Server.Host != "tmux" {
		return b.probePriorBindingReason(ctx, b.root, old)
	}
	if b.host == nil {
		return core.EndpointProbe{}, errors.New("tmux is unavailable")
	}
	return b.host.ProbeBinding(ctx, ports.PaneRef{Server: old.Server.Socket, PaneID: old.PaneID})
}

// proveMoveSource is native verified_stop::prove: everything a stop could not
// safely act on is refused, and an agent that already ended is proven too.
func proveMoveSource(ctx context.Context, bindings bindingCLI, snapshot core.ResumeSnapshot, old core.Binding) (moveSource, *output.Failure) {
	probe, err := bindings.probeMoveSource(ctx, old)
	if err != nil {
		return moveSource{}, bindingFailure("RECONCILIATION_FAILED", fmt.Sprintf(
			"The %s host could not answer for %s's old pane, so its agent was not stopped. It said: %s.",
			old.Server.Host, snapshot.Identity.Name, strings.TrimSuffix(err.Error(), ".")), 1)
	}
	evidence, _ := core.EvaluateBinding(snapshot.Identity, &old, probe)
	if evidence == core.BindingMarkerMismatch {
		return moveSource{}, movePaneWithoutMark(snapshot.Identity, old, probe)
	}
	if evidence == core.BindingUnknown {
		return moveSource{}, moveRefusal("RUNTIME_CONFLICT", fmt.Sprintf(
			"The %s host did not give a usable answer for %s's old pane, so its agent was not stopped. Make sure that %s is running and responds.",
			old.Server.Host, snapshot.Identity.Name, old.Server.Host))
	}
	session := snapshot.Selected
	if old.Session.Runtime == nil && evidence == core.BindingActive {
		// Its start failed before an agent was recorded (#9137). A start that
		// comes later shows its launch when the binding is taken over.
		other, err := beyondShells(ctx, old)
		if err != nil {
			failure := moveRefusal("PROCESS_ERROR", fmt.Sprintf(
				"The computer did not tell what runs in %s's old pane %s, so nothing was stopped.", snapshot.Identity.Name, old.PaneID))
			failure.Suggestion = "Run the same command again: " + resumeCommand(snapshot.Identity.Name)
			return moveSource{}, failure
		}
		if other == "" {
			return moveSource{old: old, evidence: evidence}, nil
		}
		return moveSource{}, moveByHand("RESUME_UNAVAILABLE", snapshot, old,
			"TMT did not record which process runs %s's remembered session in pane %s, and "+
				strings.ReplaceAll(clistyle.Escape(other), "%", "%%")+" runs there, so nothing was stopped.")
	}
	if old.Session.Runtime == nil || old.Session.Runtime.PID == 0 || old.Session.Runtime.PID > math.MaxInt32 {
		return moveSource{}, moveByHand("RESUME_UNAVAILABLE", snapshot, old,
			"TMT did not record which process runs %s's remembered session in pane %s, so nothing was stopped.")
	}
	expected := runtime.Incarnation{PID: int(old.Session.Runtime.PID), Start: old.Session.Runtime.StartIdentity}
	observer := runtime.Observer{Process: process.Runner{}}
	observed, err := observer.Observe(ctx, expected.PID)
	if err != nil {
		return moveSource{}, moveRefusal("PROCESS_ERROR", "Could not observe the recorded agent.")
	}
	source := moveSource{old: old, expected: expected, evidence: evidence}
	switch observed.Match(expected) {
	case runtime.Alive:
		if evidence != core.BindingActive {
			return moveSource{}, moveRefusal("RUNTIME_CONFLICT", fmt.Sprintf(
				"%s's agent still runs in process %d, but no longer in the pane that TMT recorded, so it was not stopped. Exit it there.",
				snapshot.Identity.Name, expected.PID))
		}
		// Only a stop needs to know that this agent runs the session to move.
		if running := old.Session.ProviderSessionID; session == nil || running == nil || *running != session.ProviderSession {
			return moveSource{}, bindings.moveWithoutSession(snapshot.Identity.Name, old)
		}
		if old.Session.Runtime.PID == old.PanePID {
			return moveSource{}, moveRefusal("RUNTIME_CONFLICT", fmt.Sprintf(
				"%s's agent is the only process of pane %s, and stopping it would close that pane. It was not stopped. Exit it there.",
				snapshot.Identity.Name, old.PaneID))
		}
		if main, err := terminalProgram(ctx, observer, session, old, expected); err != nil || !main.Same(expected) {
			return moveSource{}, moveByHand("RESUME_UNSUPPORTED", snapshot, old,
				"TMT cannot prove that it would stop only %s's agent in pane %s, because its process may serve other sessions. Nothing was stopped.")
		}
		source.alive = true
	case runtime.Gone:
	default:
		if observed.State != runtime.Suspended {
			return moveSource{}, moveRefusal("RUNTIME_CONFLICT", fmt.Sprintf(
				"TMT could not check whether %s's agent in pane %s has ended, so it was not stopped.", snapshot.Identity.Name, old.PaneID))
		}
		return moveSource{}, moveRefusal("RUNTIME_CONFLICT", fmt.Sprintf(
			"%s's agent in pane %s is suspended, so it was not stopped. Continue it there with fg.", snapshot.Identity.Name, old.PaneID))
	}
	return source, nil
}

// beyondShells names what runs beside shells in the pane of a member without a
// recorded agent, or answers "": then no agent runs there. What an agent that
// ended leaves behind, such as its last hook, has a moment to end too.
func beyondShells(ctx context.Context, old core.Binding) (other string, err error) {
	if old.PanePID == 0 || old.PanePID > math.MaxInt32 {
		return "", errors.New("the pane has no process")
	}
	observer := runtime.Observer{Process: process.Runner{}}
	ctx, cancel := context.WithTimeout(ctx, tmux.RequiredCallerTimeout)
	defer cancel()
	return untilNothing(ctx, settleLaunchLimit, func() (string, error) {
		return observer.OtherInTerminal(ctx, int(old.PanePID), core.ShellCommand)
	})
}

// untilNothing looks again until look finds nothing, for at most limit, and
// answers what it found last. A look that fails, as on a busy computer, takes
// nothing back: it is an error only when every look failed until ctx ended.
func untilNothing(ctx context.Context, limit time.Duration, look func() (string, error)) (string, error) {
	found := ""
	for end := time.Now().Add(limit); ; {
		now, err := look()
		if err == nil {
			found = now
		}
		if err == nil && now == "" || found != "" && time.Now().After(end) {
			return found, nil
		}
		select {
		case <-ctx.Done():
			if found == "" {
				return "", cmp.Or(err, ctx.Err())
			}
			return found, nil
		case <-time.After(endingAgentPoll):
		}
	}
}

// sameMoveServer reports whether the destination is still the server that the
// move first observed. A server that TMT has not used has no ID until the first
// member binds there, so another member may give it one in between.
func sameMoveServer(first, now core.ServerEvidence) bool {
	if first.ID == "" {
		first.ID = now.ID
	}
	return first == now
}

// requestMoveStop is native verified_stop::request with the move's own
// recheck: under the binding writer, the conversation to move, the
// still-unbound destination with the same pane process, and proveAgent for the
// old agent hold, then the exact incarnation gets its one TERM. What the agent
// reported meanwhile is no change. The wait runs after the writer.
func requestMoveStop(ctx context.Context, bindings bindingCLI, store ports.Store, captured core.ResumeSnapshot, source moveSource,
	destination moveTarget, server core.ServerEvidence, target core.PaneObservation,
) *output.Failure {
	observer := runtime.Observer{Process: process.Runner{}}
	stopper := verifiedstop.Stopper{Observer: observer}
	prove := func(ctx context.Context) (runtime.Incarnation, error) {
		return terminalProgram(ctx, observer, captured.Selected, source.old, source.expected)
	}
	var pending verifiedstop.Pending
	err := store.Write(ctx, func(tx ports.StoreTx) error {
		current, err := tx.Bindings().ReadResume(captured.Identity.ID)
		if err != nil {
			return err
		}
		if current == nil || current.Identity != captured.Identity || !sameMovedAttachment(current.PriorBinding, source.old) ||
			!sameMovedSession(current, captured) {
			return moveRefusal("IDENTITY_CONFLICT", "The member got another agent, terminal or conversation before the stop.")
		}
		const changed = "The source or destination ownership changed before the stop."
		observed, now, err := destination.probe(ctx)
		if err != nil || !sameMoveServer(server, observed) || now == nil || now.ID != target.ID || now.PID != target.PID || now.Marker != nil ||
			!reflect.DeepEqual(now.Incarnation, target.Incarnation) {
			return moveRefusal("RUNTIME_CONFLICT", changed)
		}
		key := core.EndpointKey{Host: observed.Host, ServerID: observed.ID, PaneID: target.ID}
		occupant, err := tx.Bindings().FindByEndpoint(key)
		if err != nil {
			return err
		}
		if occupant != nil {
			return moveRefusal("IDENTITY_CONFLICT", "Another member took this pane before the stop.")
		}
		evidence := func(ctx context.Context) core.BindingEvidence {
			old, err := bindings.probeMoveSource(ctx, source.old)
			if err != nil {
				return core.BindingUnknown
			}
			evidence, _ := core.EvaluateBinding(captured.Identity, &source.old, old)
			return evidence
		}
		if !source.alive {
			if evidence(ctx) != source.evidence {
				return moveRefusal("RUNTIME_CONFLICT", changed)
			}
			return nil
		}
		proven, err := proveAgent(ctx, tx, observer, evidence, source.old)
		switch {
		case errors.Is(err, errAgentReplaced), errors.Is(err, errTerminalChanged):
			return moveRefusal("RUNTIME_CONFLICT", changed)
		case errors.Is(err, errAgentUnproven):
			return moveRefusal("RUNTIME_CONFLICT", stopNotInFront)
		case err != nil || proven.gone:
			return err
		}
		pending, err = stopper.Request(ctx, source.expected, int(source.old.PanePID), prove)
		return err
	})
	if err != nil {
		var failure *output.Failure
		if errors.As(err, &failure) {
			return failure
		}
		return moveStopFailure(err)
	}
	if err := pending.Wait(ctx); err != nil {
		return moveStopFailure(err)
	}
	return nil
}

// moveStopFailure is native StopRefusal::process: the TERM may have been
// sent, so the old agent is left for its pane.
func moveStopFailure(err error) *output.Failure {
	reason := "Could not complete the verified stop"
	switch {
	case errors.Is(err, verifiedstop.ErrTimedOut):
		reason = "The agent did not conclusively exit within the stop allowance"
	case errors.Is(err, verifiedstop.ErrUnverified):
		reason = "Could not verify the recorded agent or confirm that it exited"
	}
	return moveRefusal("PROCESS_ERROR", reason+". Exit the old agent in its pane before retrying.")
}

// sameMovedAttachment is move_binding's same_attachment after the stop: the
// same binding and recorded agent, allowing its launcher's recorded exit.
func sameMovedAttachment(current *core.Binding, old core.Binding) bool {
	if current == nil || current.ID != old.ID || current.Server != old.Server || current.PaneID != old.PaneID ||
		current.PanePID != old.PanePID || !reflect.DeepEqual(current.PaneIncarnation, old.PaneIncarnation) {
		return false
	}
	return reflect.DeepEqual(current.Session.Runtime, old.Session.Runtime) &&
		reflect.DeepEqual(current.Session.ProviderSessionID, old.Session.ProviderSessionID) &&
		reflect.DeepEqual(current.Session.LaunchOwner, old.Session.LaunchOwner)
}

// sameMovedSession is move_binding's same_session and same_choices: the
// remembered driver, mode and session, the channel and preferred driver, and
// the reported model are unchanged.
func sameMovedSession(after *core.ResumeSnapshot, before core.ResumeSnapshot) bool {
	a, b := after.Selected, before.Selected
	if a == nil || b == nil {
		// An agent that ended before it had a session, such as a tool that
		// never came up, leaves only the preferred driver.
		return a == nil && b == nil && reflect.DeepEqual(after.PreferredDriver, before.PreferredDriver)
	}
	return a.Driver == b.Driver && a.Mode == b.Mode && a.ProviderSession == b.ProviderSession &&
		reflect.DeepEqual(a.Channel, b.Channel) && reflect.DeepEqual(after.PreferredDriver, before.PreferredDriver) &&
		reflect.DeepEqual(after.ResumeModel, before.ResumeModel)
}
