package cli

import (
	"context"
	"errors"
	"io"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var errCodexHookUnavailable = errors.New("Codex lifecycle context unavailable")

type codexHookReport struct{ hookReport }

func (codexHookReport) Human(w io.Writer) error {
	_, err := io.WriteString(w, flavor.Binary+": lifecycle context unavailable; continuing without context.\n")
	return err
}

func (codexHookReport) HumanStream() output.Stream { return output.Stderr }

// classifyCodexLifecycle keeps deferred events distinct from invalid payloads.
// Native reports a lifecycle diagnostic for a payload no decoder admits.
func classifyCodexLifecycle(body []byte) (codex.LifecycleHook, bool, error) {
	if event, ok := codex.DecodeLifecycleHook(body); ok {
		return event, true, nil
	}
	if codex.IsPromptOrTurnEndHook(body) {
		return codex.LifecycleHook{}, false, nil
	}
	return codex.LifecycleHook{}, false, errCodexHookUnavailable
}

type codexHookEvidence struct {
	expected   core.Binding
	owner      core.ProcessIncarnation
	main       core.ProcessIncarnation
	observedAt uint64
	mode       core.ResumeRuntimeMode
	probe      core.EndpointProbe
}

type embeddedCodexHookProof interface {
	ProveEmbeddedCodexHook(context.Context, core.Identity, core.Binding, core.EndpointProbe,
		runtime.Incarnation, int) (runtime.Incarnation, error)
}

func prepareCodexHook(ctx context.Context, store ports.Store, launch *hookCoordinates, claim callerClaim,
	probe core.EndpointProbe, observer embeddedCodexHookProof, caller int, event codex.LifecycleHook,
) (*codexHookEvidence, error) {
	capture, err := loadHookCapture(ctx, store, launch, claim, probe)
	if err != nil || capture.Binding.ID == "" {
		return nil, err
	}
	if !validHookIncarnation(capture.Owner) {
		return nil, nil
	}
	owner := runtime.Incarnation{PID: int(capture.Owner.PID), Start: capture.Owner.StartIdentity}
	main, err := observer.ProveEmbeddedCodexHook(ctx, capture.Identity, capture.Binding, probe, owner, caller)
	if err != nil || !main.Valid() {
		return nil, err
	}
	incarnation := core.ProcessIncarnation{PID: uint64(main.PID), StartIdentity: main.Start}
	session := capture.Binding.Session
	// A refused transition on the exact admitted process gets native's
	// diagnostic. Before admission, only the writer can see staged starts.
	if session.RuntimeState != "ended" && session.Runtime != nil && *session.Runtime == incarnation &&
		session.LaunchOwner != nil && *session.LaunchOwner == capture.Owner &&
		refusesCodexThreadTransition(session, event) {
		return nil, errCodexHookUnavailable
	}
	// Native Learning::defer (session_learning.rs:637-747): a launch's start
	// on an embedded provider is admitted directly only while its binding
	// runs this exact process for this owner. Once the launch is admitted,
	// any other start (for example after a SessionEnd) cannot be staged
	// again and is refused; an unadmitted launch keeps the pending path.
	// Main activity has no lifecycle transition and gets its own current-session check.
	if launch != nil && event.Transition != "" && event.Transition != codex.HookEnded &&
		session.LaunchOwner != nil && *session.LaunchOwner == capture.Owner &&
		(session.RuntimeState != "running" || session.Runtime == nil || *session.Runtime != incarnation) {
		return nil, errCodexHookUnavailable
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &codexHookEvidence{expected: capture.Binding, owner: capture.Owner, main: incarnation,
		observedAt: capture.ObservedAtMs, mode: core.ResumeRuntimeEmbedded, probe: capture.Probe}, nil
}

func refusesCodexThreadTransition(session core.BindingSessionState, event codex.LifecycleHook) bool {
	named := session.ProviderSessionID != nil
	sameThread := named && *session.ProviderSessionID == event.Session
	awaiting := session.RuntimeState == "unknown" && session.LastTransition != nil && *session.LastTransition == "ended"
	switch event.Transition {
	case codex.HookEnded:
		return !sameThread
	case codex.HookCompacted:
		return awaiting || named && !sameThread
	case codex.HookStarted, codex.HookForked:
		return !awaiting && named && !sameThread
	default:
		return false
	}
}

// runCodexLifecycle keeps provider-facing callbacks successful while sending the
// same fixed stderr diagnostic as native when lifecycle context is unavailable.
func (app application) runCodexLifecycle(ctx context.Context, root home.Root, body []byte, launch *hookCoordinates) output.Report {
	event, accepted, err := classifyCodexLifecycle(body)
	if err != nil {
		return codexHookReport{}
	}
	if !accepted {
		return hookReport{}
	}
	var attributed *runtime.CodexDigestHostEvidence
	if launch == nil && ownerlessSharedCodexStart(event.Transition) &&
		independentCodexLocatorsAbsent(app.caller.lookup) {
		runner := app.caller.ancestry
		if runner == nil {
			runner = process.Runner{}
		}
		observer := runtime.Observer{Process: runner}
		host, err := observer.ObserveCodexDigestHost(ctx, os.Getpid())
		if err != nil {
			// An independent startup already treats failed attribution as
			// unhandled, leaving its existing unbound fallback available.
			if event.Transition != codex.HookStarted {
				return codexHookReport{}
			}
		} else {
			if host.Kind == runtime.CodexDigestHostShared {
				return app.runOwnerlessSharedCodexLifecycle(ctx, root, event, host.PID, observer)
			}
			attributed = &host
		}
	}
	if launch == nil && event.Transition == codex.HookCompacted &&
		(attributed == nil || attributed.Kind == runtime.CodexDigestHostIndependent) {
		if report, handled := app.runIndependentCompaction(ctx, root, core.DriverCodex,
			core.ResumeRuntimeEmbedded, event.Session, event.Model, attributed); handled {
			return report
		}
	}
	if launch == nil && attributed != nil && attributed.Kind == runtime.CodexDigestHostIndependent &&
		(event.Transition == codex.HookCleared || event.Transition == codex.HookResumed || event.Transition == codex.HookForked) {
		var declined bool
		use := app.independentCodexRunningStart(ctx, root, event, &declined)
		start := &independentStart{driver: core.DriverCodex, session: event.Session, refused: app.hookFailed("codex", body, false)}
		if report, handled := app.withAttributedIndependentCodex(ctx, root, nil, attributed.PID, use, start); handled && !declined {
			return report
		}
	}
	if launch == nil && event.Transition == codex.HookStarted && attributed != nil &&
		attributed.Kind == runtime.CodexDigestHostIndependent {
		use := app.independentCodexLifecycle(ctx, root, event)
		start := &independentStart{driver: core.DriverCodex, session: event.Session, refused: app.hookFailed("codex", body, false)}
		if report, handled := app.withAttributedIndependentCodex(ctx, root, nil, attributed.PID, use, start); handled {
			return report
		}
	}
	if launch == nil && event.Transition == codex.HookEnded {
		if report, handled := app.runIndependentCodexLifecycle(ctx, root, event); handled {
			return report
		}
	}
	var refresh *core.Binding
	var probe core.EndpointProbe
	err = app.withCodexHookEvidence(ctx, root, launch, event, true, process.Runner{}, func(store ports.Store, evidence codexHookEvidence) error {
		if evidence.mode == core.ResumeRuntimeShared &&
			(event.Transition == codex.HookForked ||
				evidence.expected.Session.RuntimeState != "running" && event.Transition != codex.HookEnded) {
			return errCodexHookUnavailable
		}
		debugBinding := false
		if launch != nil && app.caller.lookup != nil {
			debug, _ := app.caller.lookup("TMT_HOOK_DEBUG")
			debugBinding = debug == "1"
		}
		committed, err := commitCodexHook(ctx, store, event, evidence, debugBinding)
		if err == nil && committed {
			refresh, probe = &evidence.expected, evidence.probe
		}
		return err
	})
	if err != nil {
		return codexHookReport{}
	}
	if refresh == nil {
		if launch == nil && event.Transition != codex.HookEnded {
			context, failed, rebound := app.unboundStartContext(ctx, root, "codex", nil, event.Session, false)
			if failed {
				return app.hookFailed("codex", body, false)
			}
			if rebound != nil {
				// Native continues as Bound; the pane is bound now, so this
				// second pass cannot rebind again.
				return app.runCodexLifecycle(ctx, root, body, launch)
			}
			return hookReport{context: context}
		}
		return hookReport{}
	}
	var report hookReport
	available := true
	if event.Transition != codex.HookEnded {
		report.context, available = hookStartContext(ctx, root, *refresh, event.Session, probe, event.Transition == codex.HookCompacted)
	}
	app.refreshHookPaneBadge(ctx, root, *refresh)
	if !available {
		return codexHookReport{}
	}
	// Native observe_bound_lifecycle_event: a committed lifecycle names its server.
	noteHookWorkspace(ctx, refresh.Server)
	return report
}

// withAttributedIndependentCodex reuses the PID from the lifecycle's
// ancestry read. A tmux locator and the ordinary exact caller proof are
// still required before the independent callback can use a binding.
func (app application) withAttributedIndependentCodex(ctx context.Context, root home.Root, selection *string,
	pid int, use independentHookUse, start *independentStart,
) (output.Report, bool) {
	if pid <= 1 || !app.independentCallerHasHost(ctx, root) || !independentCodexLocatorsAbsent(app.caller.lookup) {
		return hookReport{}, false
	}
	return app.withIndependentHostHook(ctx, root, "codex", selection, func(caller int) bool { return caller == pid }, use, nil, start)
}

func ownerlessSharedCodexStart(transition codex.HookTransition) bool {
	return transition == codex.HookStarted || transition == codex.HookCleared ||
		transition == codex.HookResumed || transition == codex.HookForked || transition == codex.HookCompacted
}

// runOwnerlessSharedCodexLifecycle resolves the stored thread before looking
// up its pane. The app-server's own pane supplies neither binding nor badge.
func (app application) runOwnerlessSharedCodexLifecycle(ctx context.Context, root home.Root, event codex.LifecycleHook,
	hostPID int, observer runtime.Observer,
) output.Report {
	store, closeStore, err := app.openCodexHookStore(ctx, root)
	if err != nil {
		return codexHookReport{}
	}
	if store == nil {
		return hookReport{}
	}
	defer closeStore()

	var current *core.ResumeSnapshot
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		current, err = tx.Bindings().ReadBoundResumeBySession(core.DriverCodex, event.Session)
		return err
	}); err != nil {
		return codexHookReport{}
	}
	if current == nil || current.PriorBinding == nil {
		return hookReport{}
	}
	binding := *current.PriorBinding
	state := binding.Session
	if binding.Server.Host != "tmux" || state.LaunchOwner != nil || state.PlainProgram != nil ||
		state.Runtime == nil || state.ProviderSessionID == nil || *state.ProviderSessionID != event.Session ||
		current.Selected == nil || current.Selected.Driver != core.DriverCodex || current.Selected.ProviderSession != event.Session {
		return hookReport{}
	}
	if app.caller.probe == nil {
		return codexHookReport{}
	}
	probe, err := app.caller.probe(ctx, ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID})
	if err != nil {
		return codexHookReport{}
	}
	if evidence, _ := core.EvaluateBinding(current.Identity, &binding, probe); evidence != core.BindingActive {
		return codexHookReport{}
	}

	observed, err := observer.Observe(ctx, hostPID)
	if err != nil || observed.State != runtime.Alive || !observed.Incarnation.Valid() {
		return codexHookReport{}
	}
	shared := core.ProcessIncarnation{PID: uint64(observed.Incarnation.PID), StartIdentity: observed.Incarnation.Start}
	write := ports.IndependentSessionCommit{
		Expected: binding, Fence: current.Fence, Driver: core.DriverCodex, Mode: core.ResumeRuntimeShared,
		ProviderSession: event.Session, Model: event.Model, ObservedAtMs: hookNowMs(),
	}
	compacted := event.Transition == codex.HookCompacted
	var proposed bool
	switch {
	case compacted && shared == *state.Runtime:
		if state.RuntimeState == "running" {
			write.Next, proposed = state.Transition(shared, &event.Session, core.LaunchTransitionCompacted, nil)
		}
	case ownerlessSharedCodexStart(event.Transition) && shared == *state.Runtime:
		proposed = proposeSameProcessSharedCodexStart(&write, shared, core.LaunchTransition(event.Transition))
	case ownerlessSharedCodexStart(event.Transition) && shared != *state.Runtime:
		prior := runtime.Incarnation{PID: int(state.Runtime.PID), Start: state.Runtime.StartIdentity}
		observation, err := observer.Observe(ctx, prior.PID)
		if err != nil {
			return codexHookReport{}
		}
		proposed = proposeMovedSharedCodexStart(&write, shared, prior, observation, core.LaunchTransition(event.Transition))
	}
	if !proposed && write.Refusal == nil {
		return codexHookReport{}
	}
	write.Next.StartRefusal = nil
	var committed bool
	if err := hookCommit(ctx, store, func(tx ports.StoreTx) error {
		var err error
		committed, err = tx.Bindings().CommitIndependentSession(write)
		return oweStartText(tx, binding.ID, shared, committed && write.Refusal == nil, err)
	}); err != nil || !committed || write.Refusal != nil {
		return codexHookReport{}
	}
	text, available := hookStartContextTextWithSession(ctx, root, binding, event.Session, probe, compacted, &write.Next)
	app.refreshHookPaneBadge(ctx, root, binding)
	noteHookWorkspace(ctx, binding.Server)
	if !available {
		return codexHookReport{}
	}
	return hookReport{context: encodeHookContext(text)}
}

// Native drivers/codex.rs:199–242 admits Started, Forked and starts after a
// provider end in Unknown. Cleared and Resumed otherwise transition the key.
func proposeSameProcessSharedCodexStart(write *ports.IndependentSessionCommit, shared core.ProcessIncarnation,
	transition core.LaunchTransition,
) bool {
	state := write.Expected.Session
	afterEnd := state.RuntimeState == "unknown" && state.LastTransition != nil && *state.LastTransition == string(core.LaunchTransitionEnded)
	var proposed bool
	if transition == core.LaunchTransitionStarted || transition == core.LaunchTransitionForked || afterEnd {
		write.Next, proposed = state.Admit(shared, &write.ProviderSession, transition)
	} else {
		write.Next, proposed = state.Transition(shared, &write.ProviderSession, transition, nil)
	}
	if !proposed {
		reason := ports.StartRefusalAdmissionRefused
		write.Refusal = &reason
	}
	return proposed
}

// Prove the incumbent gone before considering admission of a different
// runtime. Admit still refuses Cleared and Compacted (binding/session.rs:476–499).
func proposeMovedSharedCodexStart(write *ports.IndependentSessionCommit, shared core.ProcessIncarnation,
	prior runtime.Incarnation, observation runtime.Observation, transition core.LaunchTransition,
) bool {
	if observation.Match(prior) != runtime.Gone {
		reason := ports.StartRefusalSharedRuntime
		write.Refusal = &reason
		return false
	}
	var proposed bool
	write.Next, proposed = write.Expected.Session.Admit(shared, &write.ProviderSession, transition)
	if !proposed {
		reason := ports.StartRefusalAdmissionRefused
		write.Refusal = &reason
	}
	return proposed
}

func (app application) withCodexHookEvidence(ctx context.Context, root home.Root, launch *hookCoordinates,
	event codex.LifecycleHook, drainBeforeSnapshot bool, runner ports.Process, apply func(ports.Store, codexHookEvidence) error,
) error {
	if scope, present := channel.ReadCodexHookScope(app.caller.lookup); present {
		return app.withSharedCodexHook(ctx, root, scope, event.Session, event.Transition != codex.HookEnded, drainBeforeSnapshot, runner, apply)
	}
	return app.withEmbeddedCodexHookEvidence(ctx, root, launch, event, drainBeforeSnapshot, runtime.Observer{Process: runner}, apply)
}

func (app application) withEmbeddedCodexHookEvidence(ctx context.Context, root home.Root, launch *hookCoordinates,
	event codex.LifecycleHook, drainBeforeSnapshot bool, observer embeddedCodexHookProof,
	apply func(ports.Store, codexHookEvidence) error,
) error {
	// Native observed_hook_pane resolves every provider callback through
	// Host::for_verified_caller, so inside a built-in member the caller is the
	// member, as for Claude and Pi.
	claim, probe, failure, builtin := app.observeVerifiedHookCaller(ctx, root)
	if !builtin {
		claim, probe, failure = app.caller.observeHook(ctx)
	}
	if failure != nil {
		if failure.Code == "PANE_NOT_FOUND" {
			return errCodexHookUnavailable
		}
		return nil
	}
	store, closeStore, err := app.openCodexHookStore(ctx, root)
	if err != nil || store == nil {
		return err
	}
	defer closeStore()
	if drainBeforeSnapshot {
		app.drainProviderSnapshot(ctx, root, store)
	}
	evidence, err := prepareCodexHook(ctx, store, launch, claim, probe, observer, os.Getpid(), event)
	if err != nil || evidence == nil {
		return err
	}
	return apply(store, *evidence)
}

func (app application) openCodexHookStore(ctx context.Context, root home.Root) (ports.Store, func(), error) {
	if app.store != nil {
		return app.store, func() {}, nil
	}
	store, err := openExistingHookStore(ctx, root)
	if err != nil || store == nil {
		return nil, nil, err
	}
	return store, func() { _ = store.Close() }, nil
}

func commitCodexHook(ctx context.Context, store ports.Store, event codex.LifecycleHook, evidence codexHookEvidence, debugBinding bool) (bool, error) {
	var kind core.CodexHookKind
	switch event.Transition {
	case codex.HookStarted:
		kind = core.CodexHookStarted
	case codex.HookResumed:
		kind = core.CodexHookResumed
	case codex.HookEnded:
		kind = core.CodexHookEnded
	case codex.HookCleared:
		kind = core.CodexHookCleared
	case codex.HookCompacted:
		kind = core.CodexHookCompacted
	case codex.HookForked:
		kind = core.CodexHookForked
	default:
		return false, nil
	}
	// Native SESSION_WRITE emits a bounded packet for binding learning
	// under TMT_HOOK_DEBUG. Pending startup uses a separate deferred stage.
	state := evidence.expected.Session
	if debugBinding && evidence.mode == core.ResumeRuntimeEmbedded && kind != core.CodexHookEnded &&
		state.RuntimeState == "running" && state.Runtime != nil && *state.Runtime == evidence.main &&
		state.LaunchOwner != nil && *state.LaunchOwner == evidence.owner {
		ctx = storage.WithHookWritePhase(ctx)
	}
	var model string
	if event.Model != nil {
		model = *event.Model
	}
	if evidence.mode == core.ResumeRuntimeEmbedded {
		ctx = storage.WithHookWriterReserve(ctx, hookCommitReserve)
	}
	var committed bool
	err := hookCommit(ctx, store, func(tx ports.StoreTx) error {
		var err error
		// A runner owns one thread for its entire lifetime. Even a resume or
		// clear from a later hook cannot replace that thread.
		if evidence.expected.Server.Host == core.BuiltinHost && state.ProviderSessionID != nil && *state.ProviderSessionID != event.Session {
			metadata, readErr := tx.Identities().ReadMetadata(evidence.expected.IdentityID)
			if readErr != nil {
				return readErr
			}
			if metadata[core.MemberHeadlessKey] != "" {
				return errCodexHookUnavailable
			}
		}
		committed, err = tx.Bindings().ObserveCodexHook(ports.CodexHookObservation{
			Expected: evidence.expected, Owner: evidence.owner, Runtime: evidence.main,
			Session: event.Session, Model: model, Kind: kind,
			Mode: evidence.mode, ObservedAtMs: evidence.observedAt,
		})
		return oweStartText(tx, evidence.expected.ID, evidence.main, committed && kind != core.CodexHookEnded, err)
	})
	if err != nil {
		noteHookWriteFailure(ctx, err)
	}
	return committed && err == nil, err
}
