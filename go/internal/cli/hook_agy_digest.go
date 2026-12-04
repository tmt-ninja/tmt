//go:build darwin || linux

package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"reflect"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/agy"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func (app application) runAgyDigest(ctx context.Context, root home.Root, out *os.File, stderr io.Writer,
	body []byte, scope *core.HookCaptureLaunch, worker, legacy bool,
) (status int, attempted bool) {
	session := agy.DigestHookSession(body)
	if session == "" {
		return 0, false
	}
	if worker {
		stop, ok := agy.DecodeStopCapture(body)
		if !ok || stop.Session != session {
			return 0, false
		}
		if err := app.prepareAgyDigestHandoff(ctx, root, out, stop, scope); err != nil {
			return reportDigestWorkerFailure(stderr, err), false
		}
		return 0, false
	}
	executable, err := os.Executable()
	if err != nil {
		return 0, false
	}
	env := invoke.OverlayEnv(os.Environ(), []string{home.EnvHome + "=" + root.Dir})
	runner := process.Runner{}
	report := runProviderDigestWorker(ctx, runner, executable, "agy", env, body, scope)
	learning := report.learningOutcome()
	defer func() { app.recordDigestOutcome(ctx, root, "agy", scope, learning) }()
	handoff := report.handoff
	if handoff == nil && (!legacy || report.refusal != "") {
		return 0, false
	}
	if handoff != nil && (handoff.Runtime == nil || !validHookIncarnation(*handoff.Runtime) || handoff.Session != session) {
		return 0, false
	}
	store, closeStore, err := app.openDigestStore(ctx, root)
	if err != nil || store == nil {
		return 0, false
	}
	defer closeStore()
	if handoff == nil {
		evidence, err := app.observeAgyDigestLaunch(ctx, store, session, scope, nil, true, runner)
		learning, attempted = publishLegacyDigestNotice(ctx, root, out, core.DriverAgy, session, evidence != nil, err, learning)
		return 0, attempted
	}
	claim := digest.ClaimedChecklist{
		Batch: core.DigestChecklist{IdentityID: handoff.Launch.IdentityID, ID: handoff.ChecklistID, AttemptToken: handoff.AttemptToken},
		Text:  handoff.Digest,
	}
	var recheckRefusal hookDigestRefusal
	recheck := func(ctx context.Context) bool {
		evidence, err := app.observeAgyDigestLaunch(ctx, store, session, &handoff.Launch, handoff.Runtime, true, runner)
		if err != nil {
			_ = errors.As(err, &recheckRefusal)
			return false
		}
		return evidence != nil && evidence.runtime == *handoff.Runtime
	}
	write := func(ctx context.Context, payload []byte) (int, error) {
		attempted = true
		return process.WriteHandoff(ctx, out, payload)
	}
	decorate := legacyDigestDecoration(legacy, root, core.DriverAgy, session)
	learning, _ = publishProviderStopDigest(ctx, store, claim, agy.EncodeDigestTurn, recheck, decorate, write, hookNowMs)
	if recheckRefusal != "" {
		learning = core.DigestLearningOutcome{Kind: core.DigestLearningRefused, Name: string(recheckRefusal)}
	}
	return 0, attempted
}

func (app application) prepareAgyDigestHandoff(ctx context.Context, root home.Root, out *os.File,
	stop agy.StopCapture, scope *core.HookCaptureLaunch,
) error {
	runner, err := process.SupervisedProbes()
	if err != nil {
		return err
	}
	if app.tmux == nil {
		return nil
	}
	client, err := app.tmux()
	if err != nil {
		return err
	}
	client.Process = runner
	app.caller.probe = client.ProbeBinding
	store, closeStore, err := app.openDigestStore(ctx, root)
	if err != nil {
		return digestWorkerStageFailure("open", err)
	}
	if store == nil {
		return nil
	}
	defer closeStore()
	// Native capture_before_digest runs without launch learning or a supplied
	// scope. Only its publication failure blocks subsequent launch admission.
	if agy.HasSetupStopObserver() {
		capture, _ := app.observeAgyDigestLaunch(ctx, store, stop.Session, nil, nil, false, runner)
		if err := app.captureAgyBeforeDigest(ctx, root, store, capture, stop, hookNowMs()); err != nil {
			return err
		}
	}
	evidence, err := app.observeAgyDigestLaunch(ctx, store, stop.Session, scope, nil, true, runner)
	if err != nil || evidence == nil {
		return err
	}
	if err := app.drainHookCapturesForDigest(ctx, root, store, evidence.launch.IdentityID); err != nil {
		return digestWorkerStageFailure("ingest", err)
	}
	claim, err := claimDigestWorkerChecklist(ctx, out, store, closeStore, digest.ClaimInput{
		IdentityID: evidence.launch.IdentityID, Opportunity: core.DigestOpportunityTurnBoundary,
		Launch:          &core.DigestLaunchFence{Expected: evidence.binding, ProviderSession: stop.Session, Driver: "agy"},
		RequireFirstFit: true, NowMs: hookNowMs(),
	})
	if err != nil || claim == nil {
		return err
	}
	return writeDigestWorkerHandoff(ctx, out, closeStore, hookDigestHandoff{
		Launch: evidence.launch, Runtime: &evidence.runtime, Session: stop.Session,
		ChecklistID: claim.Batch.ID, AttemptToken: claim.Batch.AttemptToken, Digest: claim.Text,
	})
}

func (app application) observeAgyDigestLaunch(ctx context.Context, store ports.Store, session string,
	scope *core.HookCaptureLaunch, runtimeFence *core.ProcessIncarnation, allowContinuation bool, runner ports.Process,
) (*agyDigestLaunchEvidence, error) {
	claim, probe, failure, probed, observationErr := app.caller.observeCallerWithError(ctx, allowContinuation)
	if failure != nil {
		unobserved := allowContinuation && !probed && errors.Is(observationErr, tmux.ErrCallerUnobserved)
		deadline, bounded := ctx.Deadline()
		if (probed || unobserved) && (ctx.Err() == context.DeadlineExceeded || allowContinuation && bounded && !time.Now().Before(deadline)) {
			return nil, hookDigestRefusal("launch:deadline")
		}
		if unobserved {
			return nil, hookDigestRefusal("launch:caller")
		}
		if allowContinuation && probed && observationErr != nil {
			if errors.Is(observationErr, errPinnedCallerPanePID) {
				return nil, hookDigestRefusal("launch:caller:pane")
			}
			if !tmux.IsCommandFailure(observationErr) {
				return nil, hookDigestRefusal("launch:caller_probe")
			}
		}
		return nil, nil
	}
	if probe.Server.Host != "tmux" {
		return nil, nil
	}
	endpoint := core.EndpointKey{Host: probe.Server.Host, ServerID: probe.Server.ID, PaneID: claim.pane.PaneID}
	return proveAgyDigestLaunch(ctx, store, endpoint, probe, session, scope, runtimeFence, allowContinuation, runner)
}

type agyDigestLaunchEvidence struct {
	launch    core.HookCaptureLaunch
	binding   core.Binding
	runtime   core.ProcessIncarnation
	selection string
}

// readAgyDigestTarget freezes the endpoint, binding and remembered selection
// in one read before the callback checks live process evidence.
func readAgyDigestTarget(ctx context.Context, store ports.Store, endpoint core.EndpointKey) (*ports.AgyHookTarget, *core.ResumeSnapshot, bool, error) {
	var missing bool
	var target *ports.AgyHookTarget
	var selected *core.ResumeSnapshot
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		repo := tx.Bindings()
		candidate, err := repo.ReadAgyHookTarget(endpoint)
		if err != nil {
			return err
		}
		if candidate == nil {
			missing = true
			return nil
		}
		if candidate.Binding.EndpointKey() != endpoint || candidate.CaptureSelectionFingerprint == "" {
			return nil
		}
		binding := &candidate.Binding
		remembered, err := repo.ReadResume(binding.IdentityID)
		if err != nil || remembered == nil || remembered.Identity.ID != binding.IdentityID ||
			!reflect.DeepEqual(remembered.PriorBinding, binding) {
			return err
		}
		target, selected = candidate, remembered
		return nil
	})
	return target, selected, missing, err
}

func agyDigestRemembered(selected *core.ResumeSnapshot, session string) bool {
	return selected.Selected != nil && selected.Selected.Driver == core.DriverAgy && selected.Selected.ProviderSession == session
}

// proveAgyDigestLaunch mirrors native verified_digest_launch for both the
// worker and parent. The result alone grants no capture or delivery authority.
func proveAgyDigestLaunch(ctx context.Context, store ports.Store, endpoint core.EndpointKey, probe core.EndpointProbe,
	session string, scope *core.HookCaptureLaunch, runtimeFence *core.ProcessIncarnation, allowContinuation bool, runner ports.Process,
) (*agyDigestLaunchEvidence, error) {
	if session == "" || runner == nil {
		return nil, nil
	}
	target, selected, missing, err := readAgyDigestTarget(ctx, store, endpoint)
	if err != nil {
		if !allowContinuation {
			return nil, err
		}
		if deadline, bounded := ctx.Deadline(); bounded && !time.Now().Before(deadline) {
			return nil, hookDigestRefusal("launch:deadline")
		}
		if storage.IsBusy(err) {
			return nil, hookDigestRefusal("launch:caller:storage_busy")
		}
		return nil, hookDigestRefusal("launch:caller:storage")
	}
	if target == nil {
		if allowContinuation && missing {
			return nil, agyDigestPaneCallerRefusal(ctx, endpoint, probe, runner, nil, "launch:caller")
		}
		return nil, nil
	}
	binding := target.Binding
	if runtimeFence != nil && (binding.Session.Runtime == nil || *binding.Session.Runtime != *runtimeFence) {
		return nil, nil
	}
	if binding.Session.LaunchOwner == nil {
		if !allowContinuation || binding.Session.RuntimeState != "running" || binding.Session.PlainProgram != nil {
			return nil, nil
		}
		if scope == nil {
			if runtimeFence != nil {
				return nil, nil
			}
			return nil, agyDigestBindingRefusal(ctx, selected.Identity, binding, probe, runner, nil)
		}
		recorded := binding.Session.Runtime
		if !validDigestHookLaunch(*scope) || scope.IdentityID != binding.IdentityID || scope.BindingID != binding.ID ||
			recorded == nil || !validHookIncarnation(*recorded) {
			return nil, nil
		}
		return nil, agyDigestBindingRefusal(ctx, selected.Identity, binding, probe, runner, recorded)
	}
	owner := *binding.Session.LaunchOwner
	launch := core.HookCaptureLaunch{
		IdentityID: binding.IdentityID, BindingID: binding.ID,
		OwnerPID: owner.PID, OwnerStart: owner.StartIdentity,
	}
	awaiting := agyAwaitingSession(binding.Session)
	scopeMismatch := false
	if scope != nil {
		launch.StartupInput = scope.StartupInput
		scopeMismatch = launch != *scope
		if scopeMismatch && (!allowContinuation || !validDigestHookLaunch(*scope)) {
			return nil, nil
		}
	}
	observer := runtime.Observer{Process: runner, ReportAncestryCommandExit: allowContinuation}
	if !awaiting {
		state := binding.Session.RuntimeState
		if allowContinuation && state != "running" {
			recorded := binding.Session.Runtime
			if state != "unknown" && state != "ended" || scopeMismatch || binding.Session.PlainProgram != nil ||
				recorded == nil || recorded.PID == binding.PanePID || !validHookIncarnation(*recorded) ||
				!validHookIncarnation(owner) {
				return nil, nil
			}
			return nil, agyDigestBindingRefusal(ctx, selected.Identity, binding, probe, runner, nil)
		}
		remembered := agyDigestRemembered(selected, session)
		if !allowContinuation && !remembered {
			return nil, nil
		}
		if allowContinuation && binding.Session.PlainProgram == nil &&
			agyDigestInactiveMarker(selected.Identity, binding, probe) {
			main, err := proveAgyDigestMarkerCaller(ctx, observer, binding, owner)
			if main.PID == 0 {
				return nil, err
			}
			if scopeMismatch {
				return nil, hookDigestRefusal("launch:binding")
			}
			if main != *binding.Session.Runtime || binding.Session.ProviderSessionID == nil || *binding.Session.ProviderSessionID != session {
				return nil, hookDigestRefusal("launch:session")
			}
			if !remembered {
				return nil, hookDigestRefusal("launch:remembered")
			}
			return nil, hookDigestRefusal("launch:endpoint")
		}
		prove := agy.ProveDigestStop
		if allowContinuation {
			prove = agy.ProveDigestStopProcess
		}
		main, err := prove(ctx, observer, os.Getpid(), selected.Identity, binding, probe, session, owner)
		sessionMismatch := errors.Is(err, agy.ErrDigestSessionMismatch)
		if scopeMismatch && (sessionMismatch || err == nil && main.PID != 0) {
			return nil, hookDigestRefusal("launch:binding")
		}
		if err != nil || main.PID == 0 {
			if allowContinuation {
				if sessionMismatch {
					return nil, hookDigestRefusal("launch:session")
				}
				return nil, agyDigestCallerProcessFailure(ctx, err)
			}
			return nil, err
		}
		if allowContinuation {
			if !remembered {
				return nil, hookDigestRefusal("launch:remembered")
			}
			if err := checkAgyDigestOwner(ctx, owner, observer.Observe); err != nil {
				return nil, err
			}
		}
		return &agyDigestLaunchEvidence{launch: launch, binding: binding, runtime: main, selection: target.CaptureSelectionFingerprint}, nil
	}
	if !allowContinuation || binding.Session.Runtime.PID == binding.PanePID {
		return nil, nil
	}
	if binding.Session.PlainProgram == nil && validDigestHookLaunch(launch) &&
		agyDigestInactiveMarker(selected.Identity, binding, probe) {
		main, err := proveAgyDigestMarkerCaller(ctx, observer, binding, owner)
		if main.PID == 0 {
			return nil, err
		}
		if scopeMismatch || main != *binding.Session.Runtime {
			return nil, hookDigestRefusal("launch:binding")
		}
		// Native observes the owner before the inactive endpoint prevents continuation.
		if _, err := observer.Observe(ctx, int(owner.PID)); err != nil {
			return nil, agyDigestContinuationOwnerProbeRefusal(ctx)
		}
		return nil, hookDigestRefusal("launch:binding")
	}
	if scopeMismatch {
		return nil, agyDigestBindingRefusal(ctx, selected.Identity, binding, probe, runner, nil)
	}
	main, err := agy.ProveDigestOwner(ctx, observer, os.Getpid(), selected.Identity, binding, probe, owner)
	if errors.Is(err, agy.ErrDigestSessionMismatch) || errors.Is(err, agy.ErrDigestOwnerUnconfirmed) {
		return nil, hookDigestRefusal("launch:binding")
	}
	var ownerProbe *agy.DigestOwnerProbeError
	if errors.As(err, &ownerProbe) {
		return nil, agyDigestContinuationOwnerProbeRefusal(ctx)
	}
	if err != nil || main.PID == 0 {
		return nil, agyDigestCallerProcessFailure(ctx, err)
	}
	expected, changed, err := commitAgyHookContinuation(ctx, store, *target, owner, main, session)
	if err != nil {
		return nil, agyDigestContinuationFailure(ctx, "write", err)
	}
	if !changed {
		return nil, hookDigestRefusal("launch:binding")
	}
	return finishAgyDigestContinuation(ctx, store, endpoint, probe, launch, owner, main, session, expected, observer.Observe)
}

// agyDigestInactiveMarker requires an observed empty or competing marker on the same live pane.
func agyDigestInactiveMarker(identity core.Identity, binding core.Binding, probe core.EndpointProbe) bool {
	if len(probe.Panes) != 1 {
		return false
	}
	pane := probe.Panes[0]
	if pane.Incarnation == nil || binding.PaneIncarnation == nil || *pane.Incarnation != *binding.PaneIncarnation ||
		!validHookIncarnation(core.ProcessIncarnation{PID: pane.PID, StartIdentity: *pane.Incarnation}) {
		return false
	}
	state, _ := core.EvaluateBinding(identity, &binding, probe)
	if state != core.BindingMarkerMismatch {
		return false
	}
	marker := pane.Marker
	if marker == nil {
		return pane.MarkerEmpty
	}
	if marker.IdentityID == binding.IdentityID && marker.BindingID == binding.ID ||
		marker.ServerID != binding.Server.ID || marker.PanePID != binding.PanePID ||
		!core.ValidUUID(string(marker.IdentityID)) || !core.ValidUUID(string(marker.BindingID)) {
		return false
	}
	name, err := core.ValidateExistingName(string(marker.Name))
	return err == nil && name.CanonicalName() == marker.CanonicalName
}

func proveAgyDigestMarkerCaller(ctx context.Context, observer runtime.Observer, binding core.Binding, owner core.ProcessIncarnation) (core.ProcessIncarnation, error) {
	recorded := binding.Session.Runtime
	if recorded == nil || !validHookIncarnation(*recorded) || !validHookIncarnation(owner) {
		return core.ProcessIncarnation{}, nil
	}
	main, err := observer.MainInPane(ctx, os.Getpid(), int(binding.PanePID), "agy")
	if err != nil {
		return core.ProcessIncarnation{}, agyDigestCallerProcessRefusal(ctx)
	}
	if !main.Valid() {
		return core.ProcessIncarnation{}, nil
	}
	return core.ProcessIncarnation{PID: uint64(main.PID), StartIdentity: main.Start}, nil
}

func agyDigestContinuationOwnerProbeRefusal(ctx context.Context) hookDigestRefusal {
	if deadline, bounded := ctx.Deadline(); bounded && !time.Now().Before(deadline) {
		return hookDigestRefusal("launch:deadline")
	}
	return hookDigestRefusal("launch:continuation:owner_probe")
}

func agyDigestBindingRefusal(ctx context.Context, identity core.Identity, binding core.Binding, probe core.EndpointProbe, runner ports.Process, expected *core.ProcessIncarnation) error {
	state, pane := core.EvaluateBinding(identity, &binding, probe)
	if state != core.BindingActive || pane == nil || pane.Incarnation == nil ||
		binding.PaneIncarnation == nil || *binding.PaneIncarnation != *pane.Incarnation {
		return nil
	}
	return agyDigestPaneCallerRefusal(ctx, binding.EndpointKey(), probe, runner, expected, "launch:binding")
}

// agyDigestPaneCallerRefusal verifies who made a callback before reporting a known refusal.
func agyDigestPaneCallerRefusal(ctx context.Context, endpoint core.EndpointKey, probe core.EndpointProbe,
	runner ports.Process, expected *core.ProcessIncarnation, refusal hookDigestRefusal,
) error {
	if probe.State != core.EndpointProbeLive || endpoint.Host != "tmux" || probe.Server.Host != endpoint.Host ||
		endpoint.ServerID == "" || probe.Server.ID != endpoint.ServerID || probe.Server.PID == 0 ||
		probe.Server.Socket == "" || probe.Server.StartTime == "" || len(probe.Panes) != 1 {
		return nil
	}
	pane := probe.Panes[0]
	if pane.ID == "" || pane.ID != endpoint.PaneID || pane.Incarnation == nil ||
		!validHookIncarnation(core.ProcessIncarnation{PID: pane.PID, StartIdentity: *pane.Incarnation}) {
		return nil
	}
	observer := runtime.Observer{Process: runner, ReportAncestryCommandExit: true}
	main, err := observer.MainInPane(ctx, os.Getpid(), int(pane.PID), "agy")
	if err != nil {
		return agyDigestCallerProcessRefusal(ctx)
	}
	if main.Valid() && (expected == nil || main.PID == int(expected.PID) && main.Start == expected.StartIdentity) {
		return refusal
	}
	return nil
}

// Match the final coordinate checks in native verified_digest_launch once
// continuation has committed. Unrelated drift still refuses the exact handoff.
func finishAgyDigestContinuation(ctx context.Context, store ports.Store, endpoint core.EndpointKey, probe core.EndpointProbe,
	launch core.HookCaptureLaunch, owner, main core.ProcessIncarnation, session string, expected core.Binding,
	observeOwner func(context.Context, int) (runtime.Observation, error),
) (*agyDigestLaunchEvidence, error) {
	fresh, remembered, missing, err := readAgyDigestTarget(ctx, store, endpoint)
	if err != nil {
		return nil, agyDigestContinuationFailure(ctx, "read", err)
	}
	if missing {
		return nil, hookDigestRefusal("launch:binding")
	}
	if fresh == nil {
		return nil, nil
	}
	binding := fresh.Binding
	state := binding.Session
	if binding.ID != launch.BindingID || binding.IdentityID != launch.IdentityID ||
		state.RuntimeState != "running" || state.LaunchOwner == nil || *state.LaunchOwner != owner {
		return nil, hookDigestRefusal("launch:binding")
	}
	if state.Runtime == nil || *state.Runtime != main || state.ProviderSessionID == nil || *state.ProviderSessionID != session {
		return nil, hookDigestRefusal("launch:session")
	}
	if !reflect.DeepEqual(binding, expected) {
		return nil, nil
	}
	if !agyDigestRemembered(remembered, session) {
		return nil, hookDigestRefusal("launch:remembered")
	}
	evidence, _ := core.EvaluateBinding(remembered.Identity, &binding, probe)
	switch evidence {
	case core.BindingActive:
		if err := checkAgyDigestOwner(ctx, owner, observeOwner); err != nil {
			return nil, err
		}
		return &agyDigestLaunchEvidence{launch: launch, binding: binding, runtime: main,
			selection: fresh.CaptureSelectionFingerprint}, nil
	case core.BindingEndpointLost, core.BindingMarkerMismatch:
		return nil, hookDigestRefusal("launch:endpoint")
	default:
		return nil, nil
	}
}

// Only a live observation of the same PID with a different valid start
// means reuse. Suspended, gone and zombie observations have their own result.
func checkAgyDigestOwner(ctx context.Context, owner core.ProcessIncarnation,
	observe func(context.Context, int) (runtime.Observation, error),
) error {
	expected := runtime.Incarnation{PID: int(owner.PID), Start: owner.StartIdentity}
	observation, err := observe(ctx, expected.PID)
	deadline, bounded := ctx.Deadline()
	expired := bounded && !time.Now().Before(deadline)
	if err == nil {
		switch observation.State {
		case runtime.Alive:
			if observation.Incarnation == expected {
				if expired {
					return hookDigestRefusal("launch:deadline")
				}
				return ctx.Err()
			}
			if observation.Incarnation.PID == expected.PID && observation.Incarnation.Valid() {
				return hookDigestRefusal("launch:owner")
			}
		case runtime.Gone, runtime.Suspended, runtime.UnreapedZombie:
			return hookDigestRefusal("launch:owner_not_live")
		}
	}
	if expired {
		return hookDigestRefusal("launch:deadline")
	}
	return hookDigestRefusal("launch:owner_probe")
}

func agyDigestCallerProcessFailure(ctx context.Context, err error) error {
	var probe *agy.DigestCallerProbeError
	if !errors.As(err, &probe) {
		return err
	}
	return agyDigestCallerProcessRefusal(ctx)
}

func agyDigestCallerProcessRefusal(ctx context.Context) hookDigestRefusal {
	if deadline, bounded := ctx.Deadline(); bounded && !time.Now().Before(deadline) {
		return hookDigestRefusal("launch:deadline")
	}
	return hookDigestRefusal("launch:caller:process")
}

func agyDigestContinuationFailure(ctx context.Context, stage string, err error) hookDigestRefusal {
	if ctx.Err() == context.DeadlineExceeded || errors.Is(err, errHookCommitBudget) {
		return hookDigestRefusal("launch:deadline")
	}
	if storage.IsBusy(err) {
		return hookDigestRefusal("launch:continuation:" + stage + ":busy")
	}
	return hookDigestRefusal("launch:continuation:" + stage + ":error")
}

// prepareAgyStopCapture follows native CaptureEvent::prepare for the proved
// independent launch. The transcript coordinate is left to a separately
// consented follow-up.
func prepareAgyStopCapture(ctx context.Context, store ports.CaptureStore, evidence *agyDigestLaunchEvidence,
	stop agy.StopCapture, observedAtMs uint64,
) (*core.HookCaptureEvent, error) {
	if evidence == nil || evidence.selection == "" || stop.Session == "" {
		return nil, nil
	}
	launch, binding := evidence.launch, evidence.binding
	session := binding.Session
	owner := core.ProcessIncarnation{PID: launch.OwnerPID, StartIdentity: launch.OwnerStart}
	if launch.BindingID == "" || launch.IdentityID == "" || binding.ID != launch.BindingID || binding.IdentityID != launch.IdentityID ||
		session.RuntimeState != "running" || session.PlainProgram != nil || session.ProviderSessionID == nil || *session.ProviderSessionID != stop.Session ||
		session.LaunchOwner == nil || *session.LaunchOwner != owner || !validHookIncarnation(owner) ||
		session.Runtime == nil || *session.Runtime != evidence.runtime || !validHookIncarnation(evidence.runtime) {
		return nil, nil
	}
	final := stop.Final
	if stop.Interrupted {
		final = nil
	}
	return store.PrepareHookCapture(ctx, ports.HookCapturePreparation{
		Expected: binding, Owner: owner, Runtime: evidence.runtime, Driver: "agy", ProviderSession: stop.Session,
		CaptureSelectionFingerprint: evidence.selection,
		Continuation:                stop.Continuation, Interrupted: stop.Interrupted, Final: final, ObservedAtMs: observedAtMs,
	})
}

// captureAgyBeforeDigest follows native capture_before_digest. No setup
// observer or no prepared event is ordinary non-capture. Publication failure
// blocks Digest, and only the established incompatible-queue path can replay
// the prepared event directly.
func (app application) captureAgyBeforeDigest(ctx context.Context, root home.Root, store ports.CaptureStore,
	evidence *agyDigestLaunchEvidence, stop agy.StopCapture, observedAtMs uint64,
) error {
	if evidence == nil || ctx.Err() != nil || !agy.HasSetupStopObserver() {
		return nil
	}
	event, err := prepareAgyStopCapture(ctx, store, evidence, stop, observedAtMs)
	if err != nil || event == nil {
		return nil
	}
	if stop.Final == nil && !stop.Interrupted {
		// Native observe_turn uses the same consented fallback in
		// BeforeDigest and defers usage collection to the ordinary Stop.
		final, err := agy.ResolveStopFinal(ctx, root, stop)
		if err != nil {
			return nil
		}
		if final != nil {
			stop.Final = final
			event, err = prepareAgyStopCapture(ctx, store, evidence, stop, observedAtMs)
			if err != nil || event == nil {
				return nil
			}
		}
	}
	if _, err := app.publishPreparedProviderCapture(ctx, root, store, *event); err != nil {
		return hookDigestRefusal("capture_failed")
	}
	return nil
}
