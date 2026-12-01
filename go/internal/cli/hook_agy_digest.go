//go:build darwin || linux

package cli

import (
	"context"
	"io"
	"os"
	"reflect"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/agy"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func (app application) runAgyDigest(ctx context.Context, root home.Root, out *os.File, stderr io.Writer,
	body []byte, scope *core.HookCaptureLaunch, worker bool,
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
	if handoff == nil || handoff.Runtime == nil || !validHookIncarnation(*handoff.Runtime) || handoff.Session != session {
		return 0, false
	}
	store, closeStore, err := app.openDigestStore(ctx, root)
	if err != nil || store == nil {
		return 0, false
	}
	defer closeStore()
	claim := digest.ClaimedChecklist{
		Batch: core.DigestChecklist{IdentityID: handoff.Launch.IdentityID, ID: handoff.ChecklistID, AttemptToken: handoff.AttemptToken},
		Text:  handoff.Digest,
	}
	recheck := func(ctx context.Context) bool {
		evidence, err := app.observeAgyDigestLaunch(ctx, store, session, &handoff.Launch, runner)
		return err == nil && evidence != nil && evidence.runtime == *handoff.Runtime
	}
	write := func(ctx context.Context, payload []byte) (int, error) {
		attempted = true
		return process.WriteHandoff(ctx, out, payload)
	}
	learning, _ = publishProviderStopDigest(ctx, store, claim, agy.EncodeDigestTurn, recheck, nil, write, hookNowMs)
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
	evidence, err := app.observeAgyDigestLaunch(ctx, store, stop.Session, scope, runner)
	if err != nil || evidence == nil {
		return err
	}
	if err := app.captureAgyBeforeDigest(ctx, root, store, evidence, stop, hookNowMs()); err != nil {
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
	scope *core.HookCaptureLaunch, runner ports.Process,
) (*agyDigestLaunchEvidence, error) {
	claim, probe, failure, probed := app.caller.observeCaller(ctx)
	if failure != nil {
		if probed && ctx.Err() == context.DeadlineExceeded {
			return nil, hookDigestRefusal("launch:deadline")
		}
		return nil, nil
	}
	if probe.Server.Host != "tmux" {
		return nil, nil
	}
	endpoint := core.EndpointKey{Host: probe.Server.Host, ServerID: probe.Server.ID, PaneID: claim.pane.PaneID}
	return proveAgyDigestLaunch(ctx, store, endpoint, probe, session, scope, runner)
}

type agyDigestLaunchEvidence struct {
	launch    core.HookCaptureLaunch
	binding   core.Binding
	runtime   core.ProcessIncarnation
	selection string
}

// proveAgyDigestLaunch freezes the endpoint binding and remembered pair in
// one read, then proves the independent callback against that exact snapshot.
// The result grants no capture or delivery authority.
func proveAgyDigestLaunch(ctx context.Context, store ports.Store, endpoint core.EndpointKey, probe core.EndpointProbe,
	session string, scope *core.HookCaptureLaunch, runner ports.Process,
) (*agyDigestLaunchEvidence, error) {
	if session == "" || runner == nil {
		return nil, nil
	}
	var selected *core.ResumeSnapshot
	var selection string
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		repo := tx.Bindings()
		target, err := repo.ReadAgyHookTarget(endpoint)
		if err != nil || target == nil || target.Binding.EndpointKey() != endpoint || target.CaptureSelectionFingerprint == "" {
			return err
		}
		binding := &target.Binding
		remembered, err := repo.ReadResume(binding.IdentityID)
		if err != nil || remembered == nil || remembered.Identity.ID != binding.IdentityID ||
			!reflect.DeepEqual(remembered.PriorBinding, binding) || remembered.Selected == nil ||
			remembered.Selected.Driver != "agy" || remembered.Selected.ProviderSession != session {
			return err
		}
		selected, selection = remembered, target.CaptureSelectionFingerprint
		return nil
	})
	if err != nil || selected == nil {
		return nil, err
	}
	binding := *selected.PriorBinding
	if binding.Session.LaunchOwner == nil {
		return nil, nil
	}
	owner := *binding.Session.LaunchOwner
	launch := core.HookCaptureLaunch{
		IdentityID: binding.IdentityID, BindingID: binding.ID,
		OwnerPID: owner.PID, OwnerStart: owner.StartIdentity,
	}
	if scope != nil {
		launch.StartupInput = scope.StartupInput
		if launch != *scope {
			return nil, nil
		}
	}
	main, err := agy.ProveDigestStop(ctx, runtime.Observer{Process: runner}, os.Getpid(),
		selected.Identity, binding, probe, session, owner)
	if err != nil || main.PID == 0 {
		return nil, err
	}
	return &agyDigestLaunchEvidence{launch: launch, binding: binding, runtime: main, selection: selection}, nil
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
	if _, err := app.publishPreparedProviderCapture(ctx, root, store, *event); err != nil {
		return hookDigestRefusal("capture_failed")
	}
	return nil
}
