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
	"github.com/tmt-ninja/tmt/go/internal/output"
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
	resolved, failure := app.callbackRoot(root)
	if failure != nil {
		// Native digest_hook_command.rs:85,334–354 reports the config
		// refusal only to the worker supervisor and keeps the provider fail-open.
		if worker {
			return reportDigestWorkerFailure(stderr, hookDigestRefusal("worker:config"))
		}
		return 0
	}
	root = resolved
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
			// Native TurnMode::BeforeDigest carries no usage follow-up (:538).
			event, err := prepareClaudeStopCapture(ctx, store, capture, stop, main, false)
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
	if launch == nil && !activityOnly && app.observeIndependentClaudeStop(ctx, root, stop, nil, false) {
		return
	}
	store, closeStore, err := app.openDigestStore(ctx, root)
	if err != nil || store == nil {
		return
	}
	defer closeStore()
	capture, main, err := app.proveClaudeStop(ctx, root, store, stop, launch, process.Runner{}, claudeOrdinaryStop)
	if err == hookDigestRefusal("launch:binding") && launch != nil && validDigestHookLaunch(*launch) {
		if activityOnly && claude.HasSetupStopObserver() {
			return
		}
		app.store = store
		app.observeIndependentClaudeStop(ctx, root, stop, &hookCoordinates{IdentityID: launch.IdentityID, BindingID: launch.BindingID}, activityOnly)
		return
	}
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
	// Native observe_turn: a committed or duplicate capture names its server;
	// an unpublished one is the turn end's silent Err.
	// Native observe_turn: the full turn end carries the consented usage
	// follow-up (provider_hook_command.rs:504-507, :537-541).
	captured, err := app.recordClaudeStop(ctx, root, store, capture, stop, main, !activityOnly && claude.UsageConsented(root))
	if err != nil {
		noteHookFailure(ctx)
	} else if captured {
		noteHookWorkspace(ctx, capture.Binding.Server)
	}
}

func (app application) observeIndependentClaudeStop(ctx context.Context, root home.Root, stop claude.Stop, launch *hookCoordinates, activityOnly bool) bool {
	if activityOnly {
		stop.Final = nil
	}
	var selection string
	_, handled := app.withIndependentClaude(ctx, root, &selection, func(store ports.Store, current *core.ResumeSnapshot,
		_ core.EndpointProbe, runtime core.ProcessIncarnation, read func() (*core.ResumeSnapshot, error),
	) output.Report {
		if launch != nil && !reboundClaudeTurn(current, runtime, *launch, stop.Session) {
			return hookReport{}
		}
		capture, ok := store.(ports.CaptureStore)
		if !ok {
			return hookReport{}
		}
		current = admitIndependentHookKey(ctx, store, current, runtime, core.DriverClaude, stop.Session, read)
		if current == nil || !hookCommitAllowed(ctx) {
			return hookReport{}
		}
		binding := *current.PriorBinding
		preparation := ports.HookCapturePreparation{
			Expected: binding, Runtime: runtime, Driver: core.DriverClaude, ProviderSession: stop.Session,
			Model: stop.Model, Continuation: stop.Continuation, Final: stop.Final, ObservedAtMs: hookNowMs(),
			CaptureSelectionFingerprint: selection,
		}
		// Native observe_turn queues the consented usage follow-up with the
		// full turn end only (provider_hook_command.rs:504-507, :537-541).
		preparation.FollowUp = turnEndFollowUp(!activityOnly && claude.UsageConsented(root), stop.Transcript)
		event, err := capture.PrepareHookCapture(ctx, preparation)
		if err != nil {
			noteHookFailure(ctx)
		} else if event != nil {
			app.publishIndependentStop(ctx, root, preparation, *event)
		}
		return hookReport{}
	})
	return handled
}

func (app application) publishIndependentStop(ctx context.Context, root home.Root,
	preparation ports.HookCapturePreparation, event core.HookCaptureEvent,
) {
	captured, err := settlePreparedProviderCapture(ctx, event, func(ctx context.Context, event core.HookCaptureEvent) (core.HookPublication, error) {
		return app.publishHookCapture(ctx, root, event)
	}, func(ctx context.Context, event core.HookCaptureEvent) (core.HookCaptureReceipt, error) {
		writer, err := openExistingHookStore(ctx, root)
		if err != nil {
			return core.HookCaptureReceipt{}, err
		}
		if writer == nil {
			return core.HookCaptureReceipt{}, errors.New("direct capture writer unavailable")
		}
		receipt, err := writer.CommitIndependentDirectCapture(ctx, event, preparation)
		closeErr := writer.Close()
		if err == nil {
			err = closeErr
		}
		if err == nil {
			app.finishDirectHookUsage(ctx, root, event)
		}
		return receipt, err
	},
		func(publication core.HookPublication, cause error) {
			if event.Capture == nil || event.Capture.Response == nil {
				return
			}
			writer, err := openExistingHookStore(ctx, root)
			if err != nil || writer == nil {
				return
			}
			defer writer.Close()
			_ = writer.RecordUnpublishedCapture(ctx, event, publication, cause)
		})
	if err != nil {
		noteHookFailure(ctx)
	} else if captured {
		noteHookWorkspace(ctx, preparation.Expected.Server)
	}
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
	claim, probe, failure, probed := app.observeVerifiedHookCaller(ctx, root)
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
	capture, selection, remembered, err := selectHookCapture(ctx, store, launch, claim, probe, mode == claudeDigestFullProof, nil)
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
	case hookCaptureWrongBinding, hookCaptureNoOwner, hookCaptureConflictingCoordinates:
		return claude.StartupCapture{}, core.ProcessIncarnation{}, hookDigestRefusal("launch:binding")
	case hookCaptureBindingRefusalNeedsCaller, hookCaptureInactiveBindingNeedsCaller:
		binding := &capture.Binding
		if binding.PaneIncarnation == nil || binding.Session.PlainProgram != nil {
			return claude.StartupCapture{}, core.ProcessIncarnation{}, nil
		}
		state := binding.Session
		awaitingScopeConflict := selection == hookCaptureBindingRefusalNeedsCaller && state.RuntimeState != "running"
		if awaitingScopeConflict && !hookAwaitingNextSession(state) {
			return claude.StartupCapture{}, core.ProcessIncarnation{}, nil
		}
		evidence, _ := core.EvaluateBinding(capture.Identity, binding, probe)
		active := evidence == core.BindingActive
		if !active && (selection != hookCaptureBindingRefusalNeedsCaller || !digestInactiveMarker(capture.Identity, *binding, probe)) {
			return claude.StartupCapture{}, core.ProcessIncarnation{}, nil
		}
		if awaitingScopeConflict || !active {
			if scope == nil || !validDigestHookLaunch(*scope) ||
				state.Runtime == nil || !validHookIncarnation(*state.Runtime) ||
				state.LaunchOwner == nil || !validHookIncarnation(*state.LaunchOwner) {
				return claude.StartupCapture{}, core.ProcessIncarnation{}, nil
			}
		}
		return claude.StartupCapture{}, core.ProcessIncarnation{}, claudeDigestTmuxCallerRefusal(ctx, claim, probe, runner, reportedPID, "launch:binding")
	}
	if capture.Binding.ID == "" {
		return claude.StartupCapture{}, core.ProcessIncarnation{}, nil
	}
	observer := runtime.Observer{Process: runner, RequireLiveCaller: mode == claudeDigestFullProof}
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
			return continueClaudeDigest(ctx, store, func(ctx context.Context) (ports.Store, func() error, error) {
				return app.openClaudeContinuationStore(ctx, root)
			}, capture, remembered.Fence, claim, observer, reportedPID, stop.Session)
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
		return capture, main, digestCallerProcessRefusal(ctx)
	}
	return capture, main, err
}

// digestInactiveBinding excludes rows that may continue a provider session.
func digestInactiveBinding(binding core.Binding) bool {
	state := binding.Session
	return (state.RuntimeState == "unknown" || state.RuntimeState == "ended") &&
		state.PlainProgram == nil && state.Runtime != nil && state.Runtime.PID != binding.PanePID &&
		validHookIncarnation(*state.Runtime) && state.LaunchOwner != nil && validHookIncarnation(*state.LaunchOwner) &&
		!hookAwaitingNextSession(state)
}

// continueClaudeDigest keeps the native owner, write, close and fresh-read
// order. No claim evidence leaves the function until every check passes.
func continueClaudeDigest(ctx context.Context, readStore ports.Store,
	openWriter func(context.Context) (ports.Store, func() error, error), capture claude.StartupCapture, fence core.ResumeFence,
	claim callerClaim, observer runtime.Observer, reportedPID uint32, session string,
) (claude.StartupCapture, core.ProcessIncarnation, error) {
	binding := &capture.Binding
	recorded := binding.Session.Runtime
	if session == "" || binding.Session.PlainProgram != nil || binding.PaneIncarnation == nil ||
		recorded == nil || !validHookIncarnation(*recorded) || !validHookIncarnation(capture.Owner) {
		return claude.StartupCapture{}, core.ProcessIncarnation{}, nil
	}
	evidence, _ := core.EvaluateBinding(capture.Identity, binding, capture.Probe)
	inactiveMarker := evidence != core.BindingActive && digestInactiveMarker(capture.Identity, *binding, capture.Probe)
	if evidence != core.BindingActive && !inactiveMarker {
		return claude.StartupCapture{}, core.ProcessIncarnation{}, nil
	}
	main, err := proveClaudeDigestTmuxCaller(ctx, claim, capture.Probe, observer.Process, reportedPID)
	if err != nil || !main.Valid() {
		return claude.StartupCapture{}, core.ProcessIncarnation{}, err
	}
	if uint64(main.PID) != recorded.PID || main.Start != recorded.StartIdentity {
		return claude.StartupCapture{}, core.ProcessIncarnation{}, hookDigestRefusal("launch:binding")
	}
	owner := runtime.Incarnation{PID: int(capture.Owner.PID), Start: capture.Owner.StartIdentity}
	observed, err := observer.Observe(ctx, owner.PID)
	if err != nil {
		if claudeDigestDeadlineExpired(ctx) {
			return claude.StartupCapture{}, core.ProcessIncarnation{}, hookDigestRefusal("launch:deadline")
		}
		return claude.StartupCapture{}, core.ProcessIncarnation{}, hookDigestRefusal("launch:continuation:owner_probe")
	}
	// An exact inactive marker permits diagnosis only. Native observes the
	// owner before checking the endpoint, then declines continuation.
	if observed.Match(owner) != runtime.Alive || inactiveMarker {
		return claude.StartupCapture{}, core.ProcessIncarnation{}, hookDigestRefusal("launch:binding")
	}

	event := ports.OwnedSessionContinuation{Expected: *binding, PreferencesFence: fence,
		Owner: capture.Owner, Runtime: *recorded, Session: session, ObservedAtMs: hookNowMs()}
	if err := commitDigestContinuation(ctx, openWriter, event, ports.BindingRepo.ContinueClaudeSession); err != nil {
		return claude.StartupCapture{}, core.ProcessIncarnation{}, err
	}
	fresh, err := readContinuedDigest(ctx, readStore, event, capture.Probe, core.DriverClaude, "default")
	if err != nil {
		return claude.StartupCapture{}, core.ProcessIncarnation{}, err
	}
	observed, err = observer.Observe(ctx, owner.PID)
	if err := digestOwnerRefusal(ctx, owner, observed, err); err != nil {
		return claude.StartupCapture{}, core.ProcessIncarnation{}, err
	}
	capture.Identity, capture.Binding = fresh.Identity, *fresh.PriorBinding
	return capture, *recorded, nil
}

func (app application) openClaudeContinuationStore(ctx context.Context, root home.Root) (ports.Store, func() error, error) {
	if app.store != nil {
		return app.store, func() error { return nil }, nil
	}
	return openDigestContinuationStore(ctx, root)
}

func openDigestContinuationStore(ctx context.Context, root home.Root) (ports.Store, func() error, error) {
	writer, err := openExistingHookStore(ctx, root)
	if err != nil || writer == nil {
		return nil, nil, err
	}
	return writer, writer.Close, nil
}

func commitDigestContinuation(ctx context.Context, openWriter func(context.Context) (ports.Store, func() error, error),
	event ports.OwnedSessionContinuation, write func(ports.BindingRepo, ports.OwnedSessionContinuation) (bool, error),
) error {
	writer, closeWriter, err := openWriter(ctx)
	if err != nil {
		return ownedDigestContinuationFailure(ctx, "open", err)
	}
	if writer == nil {
		if !hookCommitAllowed(ctx) {
			return hookDigestRefusal("launch:deadline")
		}
		return hookDigestRefusal("launch:continuation:open:error")
	}
	var changed bool
	err = hookCommit(ctx, writer, func(tx ports.StoreTx) error {
		var err error
		changed, err = write(tx.Bindings(), event)
		return err
	})
	closeErr := closeWriter()
	if err != nil {
		return ownedDigestContinuationFailure(ctx, "write", err)
	}
	if !changed {
		return hookDigestRefusal("launch:binding")
	}
	if closeErr != nil {
		return ownedDigestContinuationFailure(ctx, "close", closeErr)
	}
	return nil
}

func readContinuedDigest(ctx context.Context, store ports.Store, event ports.OwnedSessionContinuation,
	probe core.EndpointProbe, driver core.DriverName, requiredMode core.ResumeRuntimeMode,
) (*core.ResumeSnapshot, error) {
	var fresh *core.ResumeSnapshot
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		fresh, err = tx.Bindings().ReadResume(event.Expected.IdentityID)
		return err
	}); err != nil {
		return nil, ownedDigestContinuationFailure(ctx, "read", err)
	}
	if fresh == nil || fresh.Identity.ID != event.Expected.IdentityID || fresh.PriorBinding == nil {
		return nil, hookDigestRefusal("launch:binding")
	}
	binding := fresh.PriorBinding
	state := binding.Session
	if binding.ID != event.Expected.ID || binding.IdentityID != event.Expected.IdentityID ||
		state.RuntimeState != "running" || state.LaunchOwner == nil || *state.LaunchOwner != event.Owner {
		return nil, hookDigestRefusal("launch:binding")
	}
	if state.Runtime == nil || *state.Runtime != event.Runtime || state.ProviderSessionID == nil || *state.ProviderSessionID != event.Session {
		return nil, hookDigestRefusal("launch:session")
	}
	if selected := fresh.Selected; selected == nil || selected.Driver != driver ||
		requiredMode != "" && selected.Mode != requiredMode || selected.ProviderSession != event.Session {
		return nil, hookDigestRefusal("launch:remembered")
	}
	if evidence, _ := core.EvaluateBinding(fresh.Identity, binding, probe); evidence != core.BindingActive ||
		binding.PaneIncarnation == nil || event.Expected.PaneIncarnation == nil ||
		*binding.PaneIncarnation != *event.Expected.PaneIncarnation {
		return nil, hookDigestRefusal("launch:endpoint")
	}
	expected := event.Expected
	expected.Session.RuntimeState = "running"
	expected.Session.ProviderSessionID = &event.Session
	expected.Session.PlainProgram, expected.Session.StartRefusal = nil, nil
	if driver == core.DriverClaude && !reflect.DeepEqual(*binding, expected) {
		return nil, hookDigestRefusal("launch:binding")
	}
	return fresh, nil
}

func ownedDigestContinuationFailure(ctx context.Context, stage string, err error) hookDigestRefusal {
	if claudeDigestDeadlineExpired(ctx) {
		return hookDigestRefusal("launch:deadline")
	}
	return digestContinuationFailure(ctx, stage, err)
}

func claudeDigestDeadlineExpired(ctx context.Context) bool {
	deadline, bounded := ctx.Deadline()
	return errors.Is(ctx.Err(), context.DeadlineExceeded) || bounded && !time.Now().Before(deadline)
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
	observer := runtime.Observer{Process: runner, ReportCallerProbeFailure: true, RequireLiveCaller: true}
	main, err := observer.MainInPane(ctx, os.Getpid(), int(pane.PID), "claude")
	if err != nil || main.Valid() && reportedPID != 0 && uint64(main.PID) != uint64(reportedPID) {
		return runtime.Incarnation{}, digestCallerProcessRefusal(ctx)
	}
	return main, nil
}

func digestCallerProcessRefusal(ctx context.Context) hookDigestRefusal {
	if deadline, bounded := ctx.Deadline(); bounded && !time.Now().Before(deadline) {
		return hookDigestRefusal("launch:deadline")
	}
	return hookDigestRefusal("launch:caller:process")
}

// recordClaudeStop verifies the evidence once more against a read snapshot
// before publishing the exact event. A changed launch never grants a claim.
func (app application) recordClaudeStop(ctx context.Context, root home.Root, store ports.CaptureStore, capture claude.StartupCapture, stop claude.Stop,
	main core.ProcessIncarnation, usage bool,
) (bool, error) {
	event, err := prepareClaudeStopCapture(ctx, store, capture, stop, main, usage)
	if err != nil || event == nil {
		return false, err
	}
	return app.publishPreparedProviderCapture(ctx, root, store, *event)
}

func prepareClaudeStopCapture(ctx context.Context, store ports.CaptureStore, capture claude.StartupCapture, stop claude.Stop,
	main core.ProcessIncarnation, usage bool,
) (*core.HookCaptureEvent, error) {
	preparation := ports.HookCapturePreparation{
		Expected: capture.Binding, Owner: capture.Owner, Runtime: main, Driver: core.DriverClaude,
		ProviderSession: stop.Session, Model: stop.Model, Continuation: stop.Continuation,
		Final: stop.Final, ObservedAtMs: capture.ObservedAtMs,
	}
	preparation.FollowUp = turnEndFollowUp(usage, stop.Transcript)
	return store.PrepareHookCapture(ctx, preparation)
}

// turnEndFollowUp is native observe_turn's CaptureFollowUp for a Claude or
// Codex turn end (provider_hook_command.rs:537-541): the usage follow-up
// and the payload's transcript when usage is on. Native sets the transcript
// unconditionally (:539); dropping it without usage is Go's own
// normalisation, the one storage applies to the stored event
// (prepareCaptureEvent). These turn ends queue no learning; if one ever
// does, the transcript has to come back.
func turnEndFollowUp(usage bool, transcript *string) core.HookCaptureFollowUp {
	if !usage {
		return core.HookCaptureFollowUp{}
	}
	return core.HookCaptureFollowUp{Usage: true, Transcript: transcript}
}

func hookNowMs() uint64 { return uint64(time.Now().UnixMilli()) }
