package cli

import (
	"context"
	"errors"
	"io"
	"math"
	"os"
	"reflect"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/digest"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func (app application) runCodexDigest(ctx context.Context, root home.Root, out *os.File, stderr io.Writer, body []byte,
	scope *core.HookCaptureLaunch, worker, legacy bool,
) int {
	session := codex.DigestHookSession(body)
	if session == "" {
		return 0
	}
	event, ok := codex.DecodeActivityHook(body)
	if !ok || event.Session != session {
		return 0
	}
	if worker {
		if err := app.prepareCodexDigestHandoff(ctx, root, out, event, scope); err != nil {
			return reportDigestWorkerFailure(stderr, err)
		}
		return 0
	}
	executable, err := os.Executable()
	if err != nil {
		return 0
	}
	env := invoke.OverlayEnv(os.Environ(), []string{home.EnvHome + "=" + root.Dir})
	report := runProviderDigestWorker(ctx, process.Runner{}, executable, "codex", env, body, scope)
	learning := report.learningOutcome()
	defer func() { app.recordDigestOutcome(ctx, root, core.DriverCodex, scope, learning) }()
	handoff := report.handoff
	if handoff == nil {
		if legacy && report.refusal == "" {
			proved := false
			err := app.withCodexDigestLaunch(ctx, root, session, scope, process.Runner{},
				func(core.HookCaptureLaunch, codexHookEvidence) error {
					proved = true
					return nil
				})
			learning = finishLegacyDigestNotice(ctx, root, out, core.DriverCodex, session, proved, err, learning)
		}
		return 0
	}
	if handoff.Runtime == nil || !validHookIncarnation(*handoff.Runtime) || handoff.Session != session {
		return 0
	}
	store, closeStore, err := app.openDigestStore(ctx, root)
	if err != nil || store == nil {
		return 0
	}
	defer closeStore()
	proofApp := app
	proofApp.store = store
	claim := digest.ClaimedChecklist{
		Batch: core.DigestChecklist{IdentityID: handoff.Launch.IdentityID, ID: handoff.ChecklistID, AttemptToken: handoff.AttemptToken, ReminderResult: handoff.ReminderResult},
		Text:  handoff.Digest,
	}
	var proofRefusal hookDigestRefusal
	recheck := func(ctx context.Context) bool {
		proved := false
		err := proofApp.withCodexDigestLaunch(ctx, root, session, &handoff.Launch, process.Runner{},
			func(_ core.HookCaptureLaunch, evidence codexHookEvidence) error {
				proved = evidence.main == *handoff.Runtime
				return nil
			})
		_ = errors.As(err, &proofRefusal)
		return err == nil && proved
	}
	write := func(ctx context.Context, body []byte) (int, error) {
		return process.WriteHandoff(ctx, out, body)
	}
	decorate := legacyDigestDecoration(legacy, root, core.DriverCodex, session)
	// The settlement already retried within its own window; a printed batch
	// is never printed again, and one still claimed is reaped as uncertain.
	learning, _ = publishStopDigest(ctx, store, claim, recheck, decorate, write, hookNowMs)
	if proofRefusal != "" {
		learning = core.DigestLearningOutcome{Kind: core.DigestLearningRefused, Name: string(proofRefusal)}
	}
	return 0
}

func (app application) prepareCodexDigestHandoff(ctx context.Context, root home.Root, out *os.File,
	event codex.ActivityHook, scope *core.HookCaptureLaunch,
) error {
	runner, err := process.SupervisedProbes()
	if err != nil {
		return err
	}
	if app.tmux == nil {
		return errors.New("Codex Digest worker requires a host probe")
	}
	client, err := app.tmux()
	if err != nil {
		return err
	}
	client.Process = runner
	app.caller.probe = client.ProbeBinding
	observer := runtime.Observer{Process: runner}
	var host runtime.CodexDigestWorkerHost
	observeHost := func() (runtime.CodexDigestHostEvidence, error) {
		evidence, err := host.Observe(ctx, observer, os.Getpid())
		if err != nil {
			return runtime.CodexDigestHostEvidence{}, hookDigestRefusal("launch:host")
		}
		return evidence, nil
	}
	var capture func() error
	if codex.HasSetupStopObserver() {
		capture = func() error {
			return app.captureCodexBeforeDigest(ctx, root, event, func(apply func(ports.Store, codexHookEvidence) error) error {
				host, err := observeHost()
				if err != nil {
					return err
				}
				return app.withCodexBeforeDigestHost(ctx, root, event.Session, runner, host, apply)
			})
		}
	}
	return prepareCodexDigestWorker(
		capture,
		func() (hookDigestStore, func() error, error) { return app.openDigestStore(ctx, root) },
		observeHost,
		func(store hookDigestStore, closeStore func() error, host runtime.CodexDigestHostEvidence) error {
			return app.claimCodexDigestHandoff(ctx, root, out, event, scope, runner, store, closeStore, host)
		},
	)
}

func prepareCodexDigestWorker(
	capture func() error,
	open func() (hookDigestStore, func() error, error),
	observeHost func() (runtime.CodexDigestHostEvidence, error),
	claim func(hookDigestStore, func() error, runtime.CodexDigestHostEvidence) error,
) error {
	if capture != nil {
		if err := capture(); err != nil {
			return err
		}
	}
	store, closeStore, err := open()
	if err != nil {
		return digestWorkerStageFailure("open", err)
	}
	if store == nil {
		return nil
	}
	defer closeStore()
	host, err := observeHost()
	if err != nil {
		return err
	}
	return claim(store, closeStore, host)
}

func (app application) claimCodexDigestHandoff(ctx context.Context, root home.Root, out *os.File,
	event codex.ActivityHook, scope *core.HookCaptureLaunch, runner ports.Process,
	store hookDigestStore, closeStore func() error, host runtime.CodexDigestHostEvidence,
) error {
	app.store = store
	return app.withCodexDigestHostLaunch(ctx, root, event.Session, scope, runner, host,
		func(launch core.HookCaptureLaunch, evidence codexHookEvidence) error {
			if err := app.drainHookCapturesForDigest(ctx, root, store, launch.IdentityID); err != nil {
				return digestWorkerStageFailure("ingest", err)
			}
			claim, err := claimDigestWorkerChecklist(ctx, out, store, closeStore, digest.ClaimInput{
				IdentityID: launch.IdentityID, Opportunity: core.DigestOpportunityTurnBoundary,
				Launch: &core.DigestLaunchFence{
					Expected: evidence.expected, ProviderSession: event.Session, Driver: core.DriverCodex,
				},
				RequireFirstFit: true, NowMs: hookNowMs(),
			})
			if err != nil || claim == nil {
				return err
			}
			return writeDigestWorkerHandoff(ctx, out, closeStore, hookDigestHandoff{
				Launch: launch, Runtime: &evidence.main, Session: event.Session,
				ChecklistID: claim.Batch.ID, AttemptToken: claim.Batch.AttemptToken, Digest: claim.Text, ReminderResult: claim.Batch.ReminderResult,
			})
		})
}

// captureCodexBeforeDigest records the setup-owned Stop without using the
// worker's supplied launch. Only a failed publication blocks the fresh proof.
func (app application) captureCodexBeforeDigest(ctx context.Context, root home.Root, event codex.ActivityHook,
	prove func(func(ports.Store, codexHookEvidence) error) error,
) error {
	err := prove(func(store ports.Store, evidence codexHookEvidence) error {
		return applyCodexDigestEvidence(ctx, store, evidence, event.Session, nil,
			func(_ core.HookCaptureLaunch, evidence codexHookEvidence) error {
				capture, ok := store.(ports.CaptureStore)
				if !ok {
					return nil
				}
				prepared, err := prepareCodexTerminalCapture(ctx, capture, evidence, event, false)
				if err != nil || prepared == nil {
					return nil
				}
				if _, err := app.publishPreparedProviderCapture(ctx, root, capture, *prepared); err != nil {
					return hookDigestRefusal("capture_failed")
				}
				return nil
			})
	})
	if errors.Is(err, hookDigestRefusal("capture_failed")) {
		return err
	}
	return nil
}

func (app application) withCodexBeforeDigestHost(ctx context.Context, root home.Root, session string,
	runner ports.Process, host runtime.CodexDigestHostEvidence, apply func(ports.Store, codexHookEvidence) error,
) error {
	switch host.Kind {
	case runtime.CodexDigestHostShared:
		scope, present := channel.ReadCodexHookScope(app.caller.lookup)
		if !present || host.PID <= 0 {
			return nil
		}
		return app.withSharedCodexHookProof(ctx, root, scope, session, true, false, runner, host.PID, false, nil, apply)
	case runtime.CodexDigestHostIndependent:
		observer := attributedCodexHookProof{Observer: runtime.Observer{Process: runner}, hostPID: host.PID}
		return app.withEmbeddedCodexHookEvidence(ctx, root, nil, codex.LifecycleHook{Session: session}, false, observer, apply)
	default:
		return nil
	}
}

type attributedCodexHookProof struct {
	runtime.Observer
	hostPID int
}

func (o attributedCodexHookProof) ProveEmbeddedCodexHook(ctx context.Context, identity core.Identity, binding core.Binding,
	probe core.EndpointProbe, owner runtime.Incarnation, caller int,
) (runtime.Incarnation, error) {
	return o.ProveEmbeddedCodexDigestHook(ctx, identity, binding, probe, owner, caller, o.hostPID, nil, nil, nil)
}

func observeCodexDigestHost(ctx context.Context, runner ports.Process) (runtime.CodexDigestHostEvidence, error) {
	host, err := (runtime.Observer{Process: runner}).ObserveCodexDigestHost(ctx, os.Getpid())
	if err != nil {
		return runtime.CodexDigestHostEvidence{}, hookDigestRefusal("launch:host")
	}
	return host, nil
}

func (app application) withCodexDigestLaunch(ctx context.Context, root home.Root, session string,
	scope *core.HookCaptureLaunch, runner ports.Process, apply func(core.HookCaptureLaunch, codexHookEvidence) error,
) error {
	host, err := observeCodexDigestHost(ctx, runner)
	if err != nil {
		return err
	}
	return app.withCodexDigestHostLaunch(ctx, root, session, scope, runner, host, apply)
}

func (app application) withCodexDigestHostLaunch(ctx context.Context, root home.Root, session string,
	scope *core.HookCaptureLaunch, runner ports.Process, host runtime.CodexDigestHostEvidence,
	apply func(core.HookCaptureLaunch, codexHookEvidence) error,
) error {
	if host.Kind != runtime.CodexDigestHostShared {
		var hostPID int
		if host.Kind == runtime.CodexDigestHostIndependent {
			hostPID = host.PID
		}
		return app.withEmbeddedCodexDigestLaunch(ctx, root, session, scope, runner, hostPID, apply)
	}
	if host.PID <= 0 {
		return nil
	}
	shared, _ := channel.ReadCodexHookScope(app.caller.lookup)
	observer := runtime.Observer{Process: runner}
	return app.withSharedCodexHookProof(ctx, root, shared, session, true, false, runner, host.PID, true,
		func() error {
			return app.diagnoseMissingSharedCodexLease(ctx, root, session, scope, host.PID, observer)
		},
		func(store ports.Store, evidence codexHookEvidence) error {
			return applySharedCodexDigestEvidence(ctx, store, evidence, session, scope, observer, apply)
		})
}

func (app application) withEmbeddedCodexDigestLaunch(ctx context.Context, root home.Root, session string,
	scope *core.HookCaptureLaunch, runner ports.Process, hostPID int, apply func(core.HookCaptureLaunch, codexHookEvidence) error,
) error {
	var coordinates *hookCoordinates
	if scope != nil {
		coordinates = &hookCoordinates{
			IdentityID: scope.IdentityID, BindingID: scope.BindingID, StartupInput: scope.StartupInput,
			Owner: core.ProcessIncarnation{PID: scope.OwnerPID, StartIdentity: scope.OwnerStart},
		}
	}
	claim, probe, failure, probed, observationErr := app.caller.observeCallerWithError(ctx, true)
	if failure != nil {
		return digestTmuxCallerRefusal(ctx, probed, observationErr)
	}
	store, closeStore, err := app.openCodexHookStore(ctx, root)
	if err != nil || store == nil {
		return err
	}
	defer closeStore()
	capture, selection, awaiting, err := selectHookCapture(ctx, store, coordinates, claim, probe, false,
		func(capture claude.StartupCapture) bool { return codexDigestCanContinue(capture, scope) })
	if err != nil {
		return digestCallerStorageRefusal(ctx, err)
	}
	observer := runtime.Observer{Process: runner, ReportCallerProbeFailure: true, RequireLiveCaller: true}
	sessionState := capture.Binding.Session
	storedOwner := sessionState.LaunchOwner
	checkDigestProcess := func() error {
		// Native digest_process refuses any channel locator on an observed
		// embedded caller. No lease can establish that caller's process.
		if _, present := channel.ReadCodexHookScope(app.caller.lookup); present {
			return hookDigestRefusal("launch:process")
		}
		return nil
	}
	ownerConflict := scope != nil && selection == 0 && capture.Binding.ID != "" &&
		(storedOwner == nil || *storedOwner != capture.Owner)
	scopeConflict := selection == hookCaptureConflictingCoordinates || ownerConflict
	inactiveBinding := selection == 0 && capture.Binding.ID != "" && digestInactiveBinding(capture.Binding) &&
		(scope == nil || !ownerConflict && validDigestHookLaunch(*scope))
	ownedRuntime := sessionState.PlainProgram == nil && sessionState.Runtime != nil &&
		sessionState.Runtime.PID != capture.Binding.PanePID && validHookIncarnation(*sessionState.Runtime) &&
		storedOwner != nil && validHookIncarnation(*storedOwner)
	awaitingOwnedRuntime := ownedRuntime && hookAwaitingNextSession(sessionState)
	matchingOwnedRuntime := selection == 0 && ownedRuntime && *storedOwner == capture.Owner &&
		(scope == nil || validDigestHookLaunch(*scope))
	matchingAwaiting := matchingOwnedRuntime && awaitingOwnedRuntime
	matchingRunning := matchingOwnedRuntime && sessionState.RuntimeState == "running"
	matchedInactiveMarker := (matchingAwaiting || matchingRunning) && session != "" &&
		core.ValidUUID(string(capture.Binding.ID)) && core.ValidUUID(string(capture.Binding.IdentityID)) &&
		digestInactiveMarker(capture.Identity, capture.Binding, probe)
	awaitingInactiveMarker := matchingAwaiting && matchedInactiveMarker
	runningInactiveMarker := matchingRunning && matchedInactiveMarker
	evidenceFor := func(main runtime.Incarnation) codexHookEvidence {
		return codexHookEvidence{
			expected: capture.Binding, owner: capture.Owner,
			main:       core.ProcessIncarnation{PID: uint64(main.PID), StartIdentity: main.Start},
			observedAt: capture.ObservedAtMs, mode: core.ResumeRuntimeEmbedded, probe: capture.Probe,
		}
	}
	var callerRefusal hookDigestRefusal
	switch {
	case selection == hookCaptureNoBinding:
		callerRefusal = "launch:caller"
	case awaitingInactiveMarker:
		callerRefusal = "launch:binding"
	case runningInactiveMarker:
		callerRefusal = "launch:endpoint"
	case selection == hookCaptureNoOwner || scopeConflict || inactiveBinding:
		if selection != hookCaptureNoOwner && !inactiveBinding {
			if scope == nil || !validDigestHookLaunch(*scope) || sessionState.PlainProgram != nil ||
				sessionState.RuntimeState != "running" && !awaitingOwnedRuntime {
				return nil
			}
		}
		state, pane := core.EvaluateBinding(capture.Identity, &capture.Binding, probe)
		active := state == core.BindingActive && pane != nil && pane.Incarnation != nil && capture.Binding.PaneIncarnation != nil &&
			*pane.Incarnation == *capture.Binding.PaneIncarnation
		if !active && (!scopeConflict || state != core.BindingMarkerMismatch || !ownedRuntime ||
			!digestInactiveMarker(capture.Identity, capture.Binding, probe)) {
			return nil
		}
		callerRefusal = "launch:binding"
	}
	if callerRefusal != "" {
		for _, pane := range probe.Panes {
			if pane.ID != claim.pane.PaneID || !claim.matchesEndpoint(probe.Server, &pane) || pane.PID == 0 || pane.PID > math.MaxInt32 {
				continue
			}
			main, err := observer.MainInPane(ctx, os.Getpid(), int(pane.PID), "codex")
			if err != nil {
				return digestCallerProcessRefusal(ctx)
			}
			if !main.Valid() {
				return nil
			}
			if hostPID != 0 && main.PID != hostPID {
				return digestCallerProcessRefusal(ctx)
			}
			// With no bound context or launch owner, native refuses before
			// reaching digest_process.
			if selection != hookCaptureNoBinding && (scope != nil || storedOwner != nil) {
				if err := checkDigestProcess(); err != nil {
					return err
				}
			}
			if runningInactiveMarker {
				// A proved inactive marker can only refuse, even with an exact thread.
				return applyCodexDigestEvidence(ctx, store, evidenceFor(main), session, scope,
					func(core.HookCaptureLaunch, codexHookEvidence) error { return hookDigestRefusal("launch:endpoint") })
			}
			if awaitingInactiveMarker && uint64(main.PID) == sessionState.Runtime.PID && main.Start == sessionState.Runtime.StartIdentity {
				// Native probes the owner before the inactive marker prevents continuation.
				if _, err := observer.Observe(ctx, int(storedOwner.PID)); err != nil {
					return digestContinuationOwnerProbeRefusal(ctx)
				}
			}
			return callerRefusal
		}
		return nil
	}
	if capture.Binding.ID == "" || !validHookIncarnation(capture.Owner) {
		return nil
	}
	observer.CheckAwaitingCodexRuntime = matchingAwaiting
	owner := runtime.Incarnation{PID: int(capture.Owner.PID), Start: capture.Owner.StartIdentity}
	var verifiedLaunch *core.HookCaptureLaunch
	main, err := observer.ProveEmbeddedCodexDigestHook(ctx, capture.Identity, capture.Binding, probe, owner, os.Getpid(), hostPID, checkDigestProcess,
		func(main runtime.Incarnation) (bool, error) {
			var err error
			verifiedLaunch, err = verifyCodexDigestEvidence(ctx, store, evidenceFor(main), session, scope)
			return verifiedLaunch != nil, err
		}, func(observation runtime.Observation, err error) error {
			if !matchingAwaiting {
				return digestOwnerRefusal(ctx, owner, observation, err)
			}
			if err != nil {
				return digestContinuationOwnerProbeRefusal(ctx)
			}
			if observation.Match(owner) != runtime.Alive {
				return hookDigestRefusal("launch:binding")
			}
			return nil
		})
	if errors.Is(err, runtime.ErrEmbeddedCodexDigestAwaitingRuntimeMismatch) {
		return hookDigestRefusal("launch:binding")
	}
	if errors.Is(err, runtime.ErrEmbeddedCodexDigestSessionMismatch) {
		return hookDigestRefusal("launch:session")
	}
	var callerProbe *runtime.EmbeddedCodexCallerProbeError
	if errors.As(err, &callerProbe) {
		return digestCallerProcessRefusal(ctx)
	}
	if err != nil || !main.Valid() {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	evidence := evidenceFor(main)
	if verifiedLaunch != nil {
		return apply(*verifiedLaunch, evidence)
	}
	if matchingAwaiting && awaiting != nil {
		// The Digest store may already be held by the worker or parent.
		// The continuation has its own writer and closes it before rereading.
		openWriter := func(ctx context.Context) (ports.Store, func() error, error) {
			return openDigestContinuationStore(ctx, root)
		}
		return continueCodexDigest(ctx, store, openWriter, awaiting, evidence, session, scope, observer, apply)
	}
	return applyCodexDigestEvidence(ctx, store, evidence, session, scope, apply)
}

// Only an exact active awaiting binding needs its preferences frozen in the
// initial read. The caller and owner still have to be proved before writing.
func codexDigestCanContinue(capture claude.StartupCapture, scope *core.HookCaptureLaunch) bool {
	binding := capture.Binding
	state := binding.Session
	if binding.Server.Host != "tmux" || state.PlainProgram != nil || !hookAwaitingNextSession(state) ||
		state.Runtime == nil || !validHookIncarnation(*state.Runtime) ||
		state.Runtime.PID == binding.PanePID || state.Runtime.PID == capture.Owner.PID ||
		state.LaunchOwner == nil || *state.LaunchOwner != capture.Owner {
		return false
	}
	launch := core.HookCaptureLaunch{IdentityID: binding.IdentityID, BindingID: binding.ID,
		OwnerPID: capture.Owner.PID, OwnerStart: capture.Owner.StartIdentity, StartupInput: capture.StartupInput}
	if !validDigestHookLaunch(launch) || scope != nil && *scope != launch {
		return false
	}
	endpoint, pane := core.EvaluateBinding(capture.Identity, &binding, capture.Probe)
	return endpoint == core.BindingActive && pane != nil && pane.Incarnation != nil &&
		binding.PaneIncarnation != nil && *pane.Incarnation == *binding.PaneIncarnation
}

func continueCodexDigest(ctx context.Context, readStore ports.Store, openWriter func(context.Context) (ports.Store, func() error, error),
	awaiting *core.ResumeSnapshot, evidence codexHookEvidence, session string, scope *core.HookCaptureLaunch, observer runtime.Observer,
	apply func(core.HookCaptureLaunch, codexHookEvidence) error,
) error {
	if awaiting.Identity.ID != evidence.expected.IdentityID || !reflect.DeepEqual(awaiting.PriorBinding, &evidence.expected) {
		return hookDigestRefusal("launch:binding")
	}
	event := ports.OwnedSessionContinuation{Expected: evidence.expected, PreferencesFence: awaiting.Fence,
		Owner: evidence.owner, Runtime: evidence.main, Session: session, ObservedAtMs: hookNowMs()}
	if err := commitDigestContinuation(ctx, openWriter, event, ports.BindingRepo.ContinueCodexSession); err != nil {
		return err
	}
	// Native's fresh proof checks the harness and session. The writer sets
	// embedded mode, but verified_digest_launch does not compare the mode.
	fresh, err := readContinuedDigest(ctx, readStore, event, evidence.probe, core.DriverCodex, "")
	if err != nil {
		return err
	}
	if err := recheckCodexDigestOwner(ctx, observer, evidence.owner); err != nil {
		return err
	}
	evidence.expected = *fresh.PriorBinding
	launch := core.HookCaptureLaunch{IdentityID: evidence.expected.IdentityID, BindingID: evidence.expected.ID,
		OwnerPID: evidence.owner.PID, OwnerStart: evidence.owner.StartIdentity}
	if scope != nil {
		launch.StartupInput = scope.StartupInput
	}
	return apply(launch, evidence)
}

// Shared runtime attribution proves the owner as part of the lease proof.
// Native observes that same owner again after the remembered-session check.
func applySharedCodexDigestEvidence(ctx context.Context, store ports.Store, evidence codexHookEvidence,
	session string, scope *core.HookCaptureLaunch, observer runtime.Observer,
	apply func(core.HookCaptureLaunch, codexHookEvidence) error,
) error {
	return applyCodexDigestEvidence(ctx, store, evidence, session, scope,
		func(launch core.HookCaptureLaunch, proof codexHookEvidence) error {
			if err := recheckCodexDigestOwner(ctx, observer, proof.owner); err != nil {
				return err
			}
			return apply(launch, proof)
		})
}

func recheckCodexDigestOwner(ctx context.Context, observer runtime.Observer, expected core.ProcessIncarnation) error {
	owner := runtime.Incarnation{PID: int(expected.PID), Start: expected.StartIdentity}
	observation, err := observer.Observe(ctx, owner.PID)
	return digestOwnerRefusal(ctx, owner, observation, err)
}

func applyCodexDigestEvidence(ctx context.Context, store ports.Store, evidence codexHookEvidence,
	session string, scope *core.HookCaptureLaunch,
	apply func(core.HookCaptureLaunch, codexHookEvidence) error,
) error {
	launch, err := verifyCodexDigestEvidence(ctx, store, evidence, session, scope)
	if err != nil || launch == nil {
		return err
	}
	return apply(*launch, evidence)
}

// verifyCodexDigestEvidence checks the launch and session key before reading
// the remembered thread, in native verified_digest_launch order.
func verifyCodexDigestEvidence(ctx context.Context, store ports.Store, evidence codexHookEvidence,
	session string, scope *core.HookCaptureLaunch,
) (*core.HookCaptureLaunch, error) {
	binding := evidence.expected
	state := binding.Session
	if state.PlainProgram != nil {
		return nil, nil
	}
	launch := core.HookCaptureLaunch{
		IdentityID: binding.IdentityID, BindingID: binding.ID,
		OwnerPID: evidence.owner.PID, OwnerStart: evidence.owner.StartIdentity,
	}
	if scope != nil {
		launch.StartupInput = scope.StartupInput
	}
	if (scope != nil && launch != *scope) || state.RuntimeState != "running" ||
		state.LaunchOwner == nil || *state.LaunchOwner != evidence.owner {
		return nil, hookDigestRefusal("launch:binding")
	}
	if state.ProviderSessionID == nil || *state.ProviderSessionID != session ||
		state.Runtime == nil || *state.Runtime != evidence.main {
		return nil, hookDigestRefusal("launch:session")
	}
	var remembered *core.ResumeSnapshot
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		remembered, err = tx.Bindings().ReadResume(binding.IdentityID)
		return err
	}); err != nil {
		return nil, digestCallerStorageRefusal(ctx, err)
	}
	if remembered == nil || remembered.Identity.ID != binding.IdentityID ||
		!reflect.DeepEqual(remembered.PriorBinding, &binding) {
		return nil, nil
	}
	if selected := remembered.Selected; selected == nil || selected.Driver != core.DriverCodex ||
		selected.ProviderSession != session {
		return nil, hookDigestRefusal("launch:remembered")
	}
	return &launch, nil
}
