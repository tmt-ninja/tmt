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
	if launch == nil && event.Transition == codex.HookCompacted {
		if report, handled := app.runIndependentCompaction(ctx, root, core.DriverCodex,
			core.ResumeRuntimeEmbedded, event.Session, event.Model); handled {
			return report
		}
	}
	if launch == nil && event.Transition == codex.HookResumed {
		var declined bool
		report, handled := app.withIndependentCodex(ctx, root, nil, app.independentResumedFirstKey(ctx, root,
			core.DriverCodex, core.ResumeRuntimeEmbedded, event.Session, event.Model, &declined))
		if handled && !declined {
			return report
		}
	}
	if launch == nil && (event.Transition == codex.HookStarted || event.Transition == codex.HookEnded) {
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
		committed, err := commitCodexHook(ctx, store, event, evidence)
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

func commitCodexHook(ctx context.Context, store ports.Store, event codex.LifecycleHook, evidence codexHookEvidence) (bool, error) {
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
	var model string
	if event.Model != nil {
		model = *event.Model
	}
	var committed bool
	err := hookCommit(ctx, store, func(tx ports.StoreTx) error {
		var err error
		committed, err = tx.Bindings().ObserveCodexHook(ports.CodexHookObservation{
			Expected: evidence.expected, Owner: evidence.owner, Runtime: evidence.main,
			Session: event.Session, Model: model, Kind: kind,
			Mode: evidence.mode, ObservedAtMs: evidence.observedAt,
		})
		return err
	})
	return committed && err == nil, err
}
