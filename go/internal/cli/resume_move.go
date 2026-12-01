package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/verifiedstop"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// runResumeMove is native run.rs for resume --move of the remembered session
// into the caller's pane: select_command (a move skips the presence probe),
// the resume settings and channel, move_session::move_binding, then the bind
// and launch. Every refusal goes through move_session::launch_failure with
// what the move had done.
func (app application) runResumeMove(ctx context.Context, root home.Root, inv invocation, bindings bindingCLI,
	store ports.Store, selection identitySelection, claim callerClaim, closeStore func() error, stdout, stderr io.Writer,
) int {
	var name string
	if len(inv.operands) > 0 {
		name = inv.operands[0]
	}
	effect := effectNotLaunched
	fail := func(report *output.Failure) int {
		return publish(stdout, stderr, moveLaunchFailure(report, name, effect), false)
	}
	snapshot, failure := readResumeSnapshot(ctx, store, selection, false)
	if failure != nil {
		return fail(failure)
	}
	name = string(snapshot.Identity.Name)
	if failure := moveSelectFailure(snapshot, inv.has("retry")); failure != nil {
		return fail(failure)
	}
	selected, failure := resolveResumePlan(root, snapshot, inv.has("retry"), requestedChannelMode(inv))
	if failure != nil {
		return fail(failure)
	}
	if app.launch == nil {
		return fail(switchLaunchUnavailable())
	}
	plan, failure := prepareExactResume(ctx, root, inv, snapshot, selected, stderr)
	if failure != nil {
		return fail(failure)
	}
	plan.closeStore = closeStore
	moving, failure := app.moveBinding(ctx, bindings, store, claim, *snapshot, &effect, nil)
	if failure != nil {
		return fail(failure)
	}
	// No old binding: the ordinary bind (run.rs:486-494).
	unresumed := plan.binding
	unresumed.resume, unresumed.moving = nil, moving
	entry, failure := bindings.bind(ctx, claim.pane, claim, unresumed)
	if failure != nil {
		return fail(resumeOutputFailure(failure))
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
		return moveLaunchFailure(failure, name, effectBoundHere)
	}
	return app.launch(ctx, root, store, entry, plan, stdout, stderr)
}

// moveSelectFailure is native select_command for a move: a remembered
// session is required, and a stale one needs --retry (resume.rs:274-325).
func moveSelectFailure(snapshot *core.ResumeSnapshot, retry bool) *output.Failure {
	name := string(snapshot.Identity.Name)
	session := snapshot.Selected
	switch {
	case session == nil:
		return resumeOutputFailure(&core.RequestFailure{Code: "RESUME_UNAVAILABLE", Status: 1, Reason: "no_remembered_session",
			Message: fmt.Sprintf("%s has no remembered session to resume. Start fresh with: tmt run %s", name, name)})
	case session.StaleAtMs != nil && !retry:
		return resumeOutputFailure(&core.RequestFailure{Code: "RESUME_UNAVAILABLE", Status: 1, Reason: "session_stale",
			Message: fmt.Sprintf("%s's remembered %s session looked gone when it was last resumed. "+
				"Forget it with: tmt resume --forget %s; try it once more with: tmt resume --retry %s. "+
				"Start fresh from its notes: tmt resume --new -- %s", name, session.Driver, name, name, core.CommandWord(name))})
	}
	return nil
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
// no binding (an ordinary bind).
func (app application) moveBinding(ctx context.Context, bindings bindingCLI, store ports.Store, claim callerClaim,
	captured core.ResumeSnapshot, effect *launchEffect, handoff func(core.Binding) *output.Failure,
) (*core.ProcessIncarnation, *output.Failure) {
	if captured.Selected == nil {
		return nil, moveRefusal("RESUME_UNAVAILABLE", "There is no remembered session to move.")
	}
	refreshed, failure := readResumeSnapshot(ctx, store, identitySelection{explicit: new(string(captured.Identity.ID))}, false)
	if failure != nil {
		return nil, failure
	}
	if refreshed.Fence != captured.Fence {
		return nil, moveRefusal("IDENTITY_CONFLICT", "The session preferences changed before moving.")
	}
	old := refreshed.PriorBinding
	if old == nil {
		return nil, nil
	}
	if bindings.host == nil {
		return nil, moveRefusal("RUNTIME_CONFLICT", "The destination pane is unavailable.")
	}
	destination, err := bindings.host.ProbeBinding(ctx, claim.pane)
	if err != nil {
		return nil, moveRefusal("RUNTIME_CONFLICT", "The destination pane is unavailable.")
	}
	pane := bindingPane(destination, claim.pane)
	if pane == nil {
		return nil, moveRefusal("RUNTIME_CONFLICT", "The destination pane is unavailable.")
	}
	if old.Server.Host == destination.Server.Host && old.Server.Socket == destination.Server.Socket && old.PaneID == pane.ID {
		return nil, moveRefusal("RUNTIME_CONFLICT", "The identity is already bound to this pane; use ordinary resume here.")
	}
	if pane.Marker != nil {
		return nil, moveRefusal("RUNTIME_CONFLICT", "The destination pane has an ownership marker.")
	}
	if pane.Incarnation == nil {
		return nil, moveRefusal("RUNTIME_CONFLICT", "The destination process could not be verified.")
	}
	target := *pane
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
		return app.moveBinding(ctx, bindings, store, claim, *after, effect, nil)
	}
	if failure := requestMoveStop(ctx, bindings, store, *refreshed, source, destination.Server, target); failure != nil {
		return nil, failure
	}
	*effect = effectOldStopped
	after, failure := readResumeSnapshot(ctx, store, identitySelection{explicit: new(string(captured.Identity.ID))}, false)
	if failure != nil {
		return nil, failure
	}
	if !sameMovedAttachment(after.PriorBinding, *old) || !sameMovedSession(after, *refreshed) {
		return nil, moveRefusal("IDENTITY_CONFLICT", "The old binding or remembered session changed after the stop.")
	}
	stopped := *old.Session.Runtime
	return &stopped, nil
}

// moveSource is native verified_stop::Source: the exact recorded agent and
// what a fresh observation of it and its binding showed.
type moveSource struct {
	old      core.Binding
	expected runtime.Incarnation
	alive    bool
	evidence core.BindingEvidence
}

// proveMoveSource is native verified_stop::prove: everything a stop could not
// safely act on is refused, and an agent that already ended is proven too.
func proveMoveSource(ctx context.Context, bindings bindingCLI, snapshot core.ResumeSnapshot, old core.Binding) (moveSource, *output.Failure) {
	probe, err := bindings.host.ProbeBinding(ctx, ports.PaneRef{Server: old.Server.Socket, PaneID: old.PaneID})
	if err != nil {
		return moveSource{}, bindingFailure("RECONCILIATION_FAILED", "Could not observe the old binding's host.", 1)
	}
	evidence, _ := core.EvaluateBinding(snapshot.Identity, &old, probe)
	if evidence != core.BindingActive && evidence != core.BindingEndpointLost {
		return moveSource{}, moveRefusal("RUNTIME_CONFLICT", "The old binding's ownership could not be verified.")
	}
	session := snapshot.Selected
	if old.Session.Runtime == nil || old.Session.ProviderSessionID == nil || *old.Session.ProviderSessionID != session.ProviderSession ||
		old.Session.Runtime.PID == 0 || old.Session.Runtime.PID > math.MaxInt32 {
		return moveSource{}, moveRefusal("RESUME_UNAVAILABLE", "The old binding has no exact recorded agent session.")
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
		if old.Session.Runtime.PID == old.PanePID {
			return moveSource{}, moveRefusal("RUNTIME_CONFLICT", "The agent is the pane process; stopping it would close the pane.")
		}
		if evidence != core.BindingActive {
			return moveSource{}, moveRefusal("RUNTIME_CONFLICT", "The old agent is alive but its pane ownership is no longer verified.")
		}
		if main, err := movableProcess(ctx, observer, *session, old, expected); err != nil || main != expected {
			return moveSource{}, moveRefusal("RESUME_UNSUPPORTED", fmt.Sprintf(
				"The %s driver cannot prove a private main foreground for this %s runtime; shared/channel servers are not stopped.",
				session.Driver, session.Mode))
		}
		source.alive = true
	case runtime.Gone:
	default:
		return moveSource{}, moveRefusal("RUNTIME_CONFLICT", "The old agent is suspended or its process could not be verified.")
	}
	return source, nil
}

// movableProcess is the driver's RuntimeLifecycle::movable_process: only a
// private main foreground (never a shared Codex server) can be stopped.
func movableProcess(ctx context.Context, observer runtime.Observer, session core.ResumeSession, old core.Binding,
	expected runtime.Incarnation,
) (runtime.Incarnation, error) {
	if session.Driver == core.DriverCodex && session.Mode != "embedded" {
		return runtime.Incarnation{}, nil
	}
	return observer.MainInPane(ctx, expected.PID, int(old.PanePID), string(session.Driver))
}

// requestMoveStop is native verified_stop::request with the move's own
// recheck: under the binding writer, the captured entry and preferences, the
// still-unbound destination with the same pane process, the source evidence
// and the main proof hold, then the exact incarnation gets its one TERM. The
// wait runs after the writer.
func requestMoveStop(ctx context.Context, bindings bindingCLI, store ports.Store, captured core.ResumeSnapshot, source moveSource,
	server core.ServerEvidence, target core.PaneObservation,
) *output.Failure {
	observer := runtime.Observer{Process: process.Runner{}}
	stopper := verifiedstop.Stopper{Observer: observer}
	prove := func(ctx context.Context) (runtime.Incarnation, error) {
		return movableProcess(ctx, observer, *captured.Selected, source.old, source.expected)
	}
	var pending verifiedstop.Pending
	err := store.Write(ctx, func(tx ports.StoreTx) error {
		current, err := tx.Bindings().ReadResume(captured.Identity.ID)
		if err != nil {
			return err
		}
		if current == nil || current.Identity != captured.Identity || !reflect.DeepEqual(current.PriorBinding, &source.old) ||
			current.Fence != captured.Fence {
			return moveRefusal("IDENTITY_CONFLICT", "A binding or its session preferences changed before the stop.")
		}
		key := core.EndpointKey{Host: server.Host, ServerID: server.ID, PaneID: target.ID}
		occupant, err := tx.Bindings().FindByEndpoint(key)
		if err != nil {
			return err
		}
		if occupant != nil {
			return moveRefusal("IDENTITY_CONFLICT", "A binding or its session preferences changed before the stop.")
		}
		const changed = "The source or destination ownership changed before the stop."
		probe, err := bindings.host.ProbeBinding(ctx, ports.PaneRef{Server: server.Socket, PaneID: target.ID})
		now := bindingPane(probe, ports.PaneRef{Server: server.Socket, PaneID: target.ID})
		if err != nil || probe.Server != server || now == nil || now.PID != target.PID || now.Marker != nil ||
			!reflect.DeepEqual(now.Incarnation, target.Incarnation) {
			return moveRefusal("RUNTIME_CONFLICT", changed)
		}
		old, err := bindings.host.ProbeBinding(ctx, ports.PaneRef{Server: source.old.Server.Socket, PaneID: source.old.PaneID})
		if err != nil {
			return moveRefusal("RUNTIME_CONFLICT", changed)
		}
		if evidence, _ := core.EvaluateBinding(captured.Identity, &source.old, old); evidence != source.evidence {
			return moveRefusal("RUNTIME_CONFLICT", changed)
		}
		if !source.alive {
			return nil
		}
		if main, err := prove(ctx); err != nil || main != source.expected {
			return moveRefusal("RUNTIME_CONFLICT", "The old agent's exclusive foreground proof changed before the stop.")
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
	return a != nil && b != nil && a.Driver == b.Driver && a.Mode == b.Mode && a.ProviderSession == b.ProviderSession &&
		reflect.DeepEqual(a.Channel, b.Channel) && reflect.DeepEqual(after.PreferredDriver, before.PreferredDriver) &&
		reflect.DeepEqual(after.ResumeModel, before.ResumeModel)
}
