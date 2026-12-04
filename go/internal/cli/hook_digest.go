package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type hookDigestStore interface {
	ports.Store
	ports.DigestStore
	ports.CaptureStore
}

func (app application) openDigestStore(ctx context.Context, root home.Root) (hookDigestStore, func() error, error) {
	if app.store != nil {
		store, _ := app.store.(hookDigestStore)
		return store, func() error { return nil }, nil
	}
	store, err := openExistingHookStore(ctx, root)
	if err != nil || store == nil {
		return nil, nil, err
	}
	// Storage.Close is idempotent. Workers can close before an empty report
	// while still deferring cleanup for all other paths.
	return store, store.Close, nil
}

// runDigestHook is the hidden provider callback. Only a supervised worker
// reads and claims the checklist. Only its parent can publish to the provider.
func (app application) runDigestHook(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) int {
	if len(inv.operands) != 1 {
		return 0
	}
	provider, worker := inv.operands[0], inv.has("worker")
	agyOutputAttempted := false
	switch provider {
	case "agy":
		if !worker {
			defer func() {
				if !agyOutputAttempted {
					_, _ = io.WriteString(stdout, "{}")
				}
			}()
		}
	case "claude", "codex":
	default:
		return 0
	}
	if app.stdin == nil {
		return 0
	}
	out, ok := stdout.(*os.File)
	if !ok {
		return 0
	}
	launch, ok := decodeDigestHookLaunch(inv)
	budget := digestHookBudget(inv.options["work-budget-ms"])
	if !ok || budget <= 0 {
		return 0
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	deadline, _ := ctx.Deadline()
	body, err := process.ReadInputStdinFor(app.stdin, 64*1024, time.Until(deadline))
	if err != nil || ctx.Err() != nil {
		return 0
	}
	switch provider {
	case "agy":
		var status int
		status, agyOutputAttempted = app.runAgyDigest(ctx, root, out, stderr, body, launch, worker, inv.legacyDigest)
		return status
	case "codex":
		return app.runCodexDigest(ctx, root, out, stderr, body, launch, worker, inv.legacyDigest)
	}
	stop, ok := claude.DecodeStop(body)
	if !ok || !stop.CanOfferDigest {
		return 0
	}
	if worker {
		if err := app.prepareClaudeDigestHandoff(ctx, root, out, stop, launch); err != nil {
			return reportDigestWorkerFailure(stderr, err)
		}
		return 0
	}
	executable, err := os.Executable()
	if err != nil {
		return 0
	}
	env := invoke.OverlayEnv(os.Environ(), []string{home.EnvHome + "=" + root.Dir})
	report := runProviderDigestWorker(ctx, process.Runner{}, executable, "claude", env, body, launch)
	learning := report.learningOutcome()
	defer func() { app.recordDigestOutcome(ctx, root, core.DriverClaude, launch, learning) }()
	handoff := report.handoff
	if handoff == nil && (!inv.legacyDigest || report.refusal != "") {
		return 0
	}
	store, closeStore, err := app.openDigestStore(ctx, root)
	if err != nil || store == nil {
		return 0
	}
	defer closeStore()
	if handoff == nil {
		_, main, err := app.proveClaudeStop(ctx, root, store, stop, launch, process.Runner{}, claudeDigestFullProof)
		learning = finishLegacyDigestNotice(ctx, root, out, core.DriverClaude, stop.Session, main.PID != 0, err, learning)
		return 0
	}
	claim := digest.ClaimedChecklist{
		Batch: core.DigestChecklist{IdentityID: handoff.Launch.IdentityID, ID: handoff.ChecklistID, AttemptToken: handoff.AttemptToken},
		Text:  handoff.Digest,
	}
	write := func(ctx context.Context, body []byte) (int, error) {
		return process.WriteHandoff(ctx, out, body)
	}
	var proofRefusal hookDigestRefusal
	recheck := func(ctx context.Context) bool {
		_, main, err := app.proveClaudeStop(ctx, root, store, stop, &handoff.Launch, process.Runner{}, claudeDigestFullProof)
		_ = errors.As(err, &proofRefusal)
		return err == nil && main.PID != 0
	}
	decorate := legacyDigestDecoration(inv.legacyDigest, root, core.DriverClaude, stop.Session)
	learning, _ = publishStopDigest(ctx, store, claim, recheck, decorate, write, hookNowMs)
	if proofRefusal != "" {
		learning = core.DigestLearningOutcome{Kind: core.DigestLearningRefused, Name: string(proofRefusal)}
	}
	return 0
}

func (app application) prepareClaudeDigestHandoff(ctx context.Context, root home.Root, out *os.File, stop claude.Stop,
	launch *core.HookCaptureLaunch,
) error {
	runner, err := process.SupervisedProbes()
	if err != nil {
		return err
	}
	if app.tmux == nil {
		return errors.New("Claude Digest worker requires a host probe")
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
	return app.prepareClaudeDigestFromStore(ctx, root, out, stop, launch, store, closeStore, runner, claude.HasSetupStopObserver())
}

func (app application) prepareClaudeDigestFromStore(ctx context.Context, root home.Root, out *os.File, stop claude.Stop,
	launch *core.HookCaptureLaunch, store hookDigestStore, closeStore func() error, runner ports.Process, setupObserver bool,
) error {
	if setupObserver {
		capture, main, err := app.proveClaudeStop(ctx, root, store, stop, nil, runner, claudeDigestBeforeCapture)
		if err == nil && main.PID != 0 {
			event, err := prepareClaudeStopCapture(ctx, store, capture, stop, main)
			if err == nil && event != nil {
				if _, err := app.publishPreparedProviderCapture(ctx, root, store, *event); err != nil {
					return hookDigestRefusal("capture_failed")
				}
			}
		}
	}
	capture, main, err := app.proveClaudeStop(ctx, root, store, stop, launch, runner, claudeDigestFullProof)
	if err != nil || main.PID == 0 {
		return err
	}
	if err := app.drainHookCapturesForDigest(ctx, root, store, capture.Identity.ID); err != nil {
		return digestWorkerStageFailure("ingest", err)
	}
	claim, err := claimDigestWorkerChecklist(ctx, out, store, closeStore, digest.ClaimInput{
		IdentityID: capture.Identity.ID, Opportunity: core.DigestOpportunityTurnBoundary,
		Launch:          &core.DigestLaunchFence{Expected: capture.Binding, ProviderSession: stop.Session, Driver: core.DriverClaude},
		RequireFirstFit: true, NowMs: hookNowMs(),
	})
	if err != nil || claim == nil {
		return err
	}
	handoff := hookDigestHandoff{
		Launch: core.HookCaptureLaunch{IdentityID: capture.Identity.ID, BindingID: capture.Binding.ID,
			OwnerPID: capture.Owner.PID, OwnerStart: capture.Owner.StartIdentity, StartupInput: capture.StartupInput},
		ChecklistID: claim.Batch.ID, AttemptToken: claim.Batch.AttemptToken, Digest: claim.Text,
	}
	return writeDigestWorkerHandoff(ctx, out, closeStore, handoff)
}

// observeClaudeStop completes an ordinary or continuation Stop without
// producing provider stdout. The full observer owns final capture if setup
// has installed it; the launch-only observer can still record idle evidence.
func (app application) observeClaudeStop(ctx context.Context, root home.Root, stop claude.Stop,
	launch *core.HookCaptureLaunch, activityOnly bool,
) {
	store, closeStore, err := app.openDigestStore(ctx, root)
	if err != nil || store == nil {
		return
	}
	defer closeStore()
	capture, main, err := app.proveClaudeStop(ctx, root, store, stop, launch, process.Runner{}, claudeOrdinaryStop)
	if err != nil || main.PID == 0 {
		return
	}
	if activityOnly {
		if claude.HasSetupStopObserver() {
			return
		}
		stop.Final = nil
	}
	// Native commit_observation refuses inside the commit reserve.
	if !hookCommitAllowed(ctx) {
		return
	}
	_, _ = app.recordClaudeStop(ctx, root, store, capture, stop, main)
}

type claudeStopProofMode uint8

const (
	claudeOrdinaryStop claudeStopProofMode = iota
	claudeDigestBeforeCapture
	claudeDigestFullProof
)

func (app application) proveClaudeStop(ctx context.Context, root home.Root, store ports.Store, stop claude.Stop, scope *core.HookCaptureLaunch,
	runner ports.Process, mode claudeStopProofMode,
) (claude.StartupCapture, core.ProcessIncarnation, error) {
	forDigest := mode != claudeOrdinaryStop
	var reportedPID uint32
	if forDigest && app.caller.lookup != nil {
		if raw, present := app.caller.lookup("CLAUDE_PID"); present {
			// Native host_evidence accepts a nonzero u32, including a leading plus.
			pid, err := strconv.ParseUint(strings.TrimPrefix(raw, "+"), 10, 32)
			if err != nil || pid == 0 {
				return claude.StartupCapture{}, core.ProcessIncarnation{}, hookDigestRefusal("launch:host")
			}
			reportedPID = uint32(pid)
		}
	}
	claim, probe, failure, probed := app.observeBuiltinHookCaller(ctx, root)
	if !probed {
		var observationErr error
		claim, probe, failure, probed, observationErr = app.caller.observeCallerWithError(ctx, forDigest)
		if forDigest && failure != nil {
			return claude.StartupCapture{}, core.ProcessIncarnation{}, digestTmuxCallerRefusal(ctx, probed, observationErr)
		}
	}
	if failure != nil {
		// Native caller_failure_detail names an exhausted probe as a deadline.
		// A collapsed selector failure gives no such proof.
		if probed && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return claude.StartupCapture{}, core.ProcessIncarnation{}, hookDigestRefusal("launch:deadline")
		}
		return claude.StartupCapture{}, core.ProcessIncarnation{}, nil
	}
	var launch *hookCoordinates
	if scope != nil {
		launch = &hookCoordinates{IdentityID: scope.IdentityID, BindingID: scope.BindingID, StartupInput: scope.StartupInput,
			Owner: core.ProcessIncarnation{PID: scope.OwnerPID, StartIdentity: scope.OwnerStart}}
	}
	capture, selection, remembered, err := selectHookCapture(ctx, store, launch, claim, probe, mode == claudeDigestFullProof)
	if err != nil {
		if forDigest {
			return claude.StartupCapture{}, core.ProcessIncarnation{}, digestCallerStorageRefusal(ctx, err)
		}
		return claude.StartupCapture{}, core.ProcessIncarnation{}, nil
	}
	switch selection {
	case hookCaptureNoBinding:
		if mode == claudeDigestFullProof && probe.Server.Host == "tmux" {
			return claude.StartupCapture{}, core.ProcessIncarnation{}, claudeDigestTmuxCallerRefusal(ctx, claim, probe, runner, reportedPID, "launch:caller")
		}
		return claude.StartupCapture{}, core.ProcessIncarnation{}, hookDigestRefusal("launch:caller")
	case hookCaptureWrongBinding:
		return claude.StartupCapture{}, core.ProcessIncarnation{}, hookDigestRefusal("launch:binding")
	case hookCaptureBindingRefusalNeedsCaller, hookCaptureInactiveBindingNeedsCaller:
		binding := &capture.Binding
		if binding.PaneIncarnation == nil || binding.Session.PlainProgram != nil ||
			selection == hookCaptureBindingRefusalNeedsCaller && binding.Session.RuntimeState != "running" {
			return claude.StartupCapture{}, core.ProcessIncarnation{}, nil
		}
		if evidence, _ := core.EvaluateBinding(capture.Identity, binding, probe); evidence != core.BindingActive {
			return claude.StartupCapture{}, core.ProcessIncarnation{}, nil
		}
		return claude.StartupCapture{}, core.ProcessIncarnation{}, claudeDigestTmuxCallerRefusal(ctx, claim, probe, runner, reportedPID, "launch:binding")
	}
	if capture.Binding.ID == "" {
		return claude.StartupCapture{}, core.ProcessIncarnation{}, nil
	}
	observer := runtime.Observer{Process: runner}
	if !forDigest {
		main, err := claude.ProveStop(ctx, stop, capture, observer)
		return capture, main, err
	}
	rememberedMismatch, inactiveMarker := false, false
	var checkOwner func(context.Context, runtime.Observation, error) error
	if mode == claudeDigestFullProof {
		if remembered == nil || remembered.Identity.ID != capture.Identity.ID ||
			!reflect.DeepEqual(remembered.PriorBinding, &capture.Binding) {
			return claude.StartupCapture{}, core.ProcessIncarnation{}, nil
		}
		if probe.Server.Host == "tmux" && hookAwaitingNextSession(capture.Binding.Session) {
			return claude.StartupCapture{}, core.ProcessIncarnation{}, claudeDigestAwaitingRefusal(ctx, capture, claim, probe, runner, reportedPID)
		}
		selected := remembered.Selected
		rememberedMismatch = selected == nil || selected.Driver != core.DriverClaude || selected.ProviderSession != stop.Session
		inactiveMarker = probe.Server.Host == "tmux" && digestInactiveMarker(capture.Identity, capture.Binding, probe)
		owner := runtime.Incarnation{PID: int(capture.Owner.PID), Start: capture.Owner.StartIdentity}
		checkOwner = func(ctx context.Context, observed runtime.Observation, err error) error {
			return digestOwnerRefusal(ctx, owner, observed, err)
		}
	}
	main, err := claude.ProveDigestStop(ctx, stop, capture, observer, reportedPID, rememberedMismatch, inactiveMarker, checkOwner)
	if errors.Is(err, claude.ErrDigestEndpointMismatch) {
		return capture, main, hookDigestRefusal("launch:endpoint")
	}
	if errors.Is(err, claude.ErrDigestRememberedMismatch) {
		return capture, main, hookDigestRefusal("launch:remembered")
	}
	if errors.Is(err, claude.ErrDigestSessionMismatch) {
		return capture, main, hookDigestRefusal("launch:session")
	}
	var callerProbe *claude.DigestCallerProbeError
	if errors.As(err, &callerProbe) {
		return capture, main, claudeDigestCallerProcessRefusal(ctx)
	}
	return capture, main, err
}

// claudeDigestInactiveBinding excludes rows that may continue a provider session.
func claudeDigestInactiveBinding(binding core.Binding) bool {
	state := binding.Session
	return (state.RuntimeState == "unknown" || state.RuntimeState == "ended") &&
		state.PlainProgram == nil && state.Runtime != nil && state.Runtime.PID != binding.PanePID &&
		validHookIncarnation(*state.Runtime) && state.LaunchOwner != nil && validHookIncarnation(*state.LaunchOwner) &&
		!hookAwaitingNextSession(state)
}

// claudeDigestAwaitingRefusal names runtime drift without attempting continuation.
func claudeDigestAwaitingRefusal(ctx context.Context, capture claude.StartupCapture, claim callerClaim, probe core.EndpointProbe,
	runner ports.Process, reportedPID uint32,
) error {
	binding := &capture.Binding
	recorded := binding.Session.Runtime
	if binding.Session.PlainProgram != nil || binding.PaneIncarnation == nil ||
		recorded == nil || !validHookIncarnation(*recorded) || !validHookIncarnation(capture.Owner) {
		return nil
	}
	if evidence, _ := core.EvaluateBinding(capture.Identity, binding, probe); evidence != core.BindingActive {
		return nil
	}
	main, err := proveClaudeDigestTmuxCaller(ctx, claim, probe, runner, reportedPID)
	if err != nil {
		return err
	}
	if main.Valid() && (uint64(main.PID) != recorded.PID || main.Start != recorded.StartIdentity) {
		return hookDigestRefusal("launch:binding")
	}
	return nil
}

// claudeDigestTmuxCallerRefusal proves the caller before reporting a refusal from storage.
func claudeDigestTmuxCallerRefusal(ctx context.Context, claim callerClaim, probe core.EndpointProbe,
	runner ports.Process, reportedPID uint32, refusal hookDigestRefusal,
) error {
	main, err := proveClaudeDigestTmuxCaller(ctx, claim, probe, runner, reportedPID)
	if err != nil || !main.Valid() {
		return err
	}
	return refusal
}

func proveClaudeDigestTmuxCaller(ctx context.Context, claim callerClaim, probe core.EndpointProbe,
	runner ports.Process, reportedPID uint32,
) (runtime.Incarnation, error) {
	if !claim.matchesProbe(probe) || probe.Server.ID == "" || probe.Server.StartTime == "" || len(probe.Panes) != 1 {
		return runtime.Incarnation{}, nil
	}
	pane := probe.Panes[0]
	if pane.Incarnation == nil || !validHookIncarnation(core.ProcessIncarnation{PID: pane.PID, StartIdentity: *pane.Incarnation}) {
		return runtime.Incarnation{}, nil
	}
	observer := runtime.Observer{Process: runner, ReportCallerProbeFailure: true}
	main, err := observer.MainInPane(ctx, os.Getpid(), int(pane.PID), "claude")
	if err != nil || main.Valid() && reportedPID != 0 && uint64(main.PID) != uint64(reportedPID) {
		return runtime.Incarnation{}, claudeDigestCallerProcessRefusal(ctx)
	}
	return main, nil
}

func claudeDigestCallerProcessRefusal(ctx context.Context) hookDigestRefusal {
	if deadline, bounded := ctx.Deadline(); bounded && !time.Now().Before(deadline) {
		return hookDigestRefusal("launch:deadline")
	}
	return hookDigestRefusal("launch:caller:process")
}

// recordClaudeStop verifies the evidence once more against a read snapshot
// before publishing the exact event. A changed launch never grants a claim.
func (app application) recordClaudeStop(ctx context.Context, root home.Root, store ports.CaptureStore, capture claude.StartupCapture, stop claude.Stop,
	main core.ProcessIncarnation,
) (bool, error) {
	event, err := prepareClaudeStopCapture(ctx, store, capture, stop, main)
	if err != nil || event == nil {
		return false, err
	}
	return app.publishPreparedProviderCapture(ctx, root, store, *event)
}

func prepareClaudeStopCapture(ctx context.Context, store ports.CaptureStore, capture claude.StartupCapture, stop claude.Stop,
	main core.ProcessIncarnation,
) (*core.HookCaptureEvent, error) {
	return store.PrepareHookCapture(ctx, ports.HookCapturePreparation{
		Expected: capture.Binding, Owner: capture.Owner, Runtime: main, Driver: core.DriverClaude,
		ProviderSession: stop.Session, Model: stop.Model, Continuation: stop.Continuation,
		Final: stop.Final, ObservedAtMs: capture.ObservedAtMs,
	})
}

func hookNowMs() uint64 { return uint64(time.Now().UnixMilli()) }
