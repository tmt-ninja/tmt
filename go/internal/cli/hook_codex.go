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
	// NOT PORTED (GO2-09): correlated turn start/end and continuation end.
	if _, ok := codex.DecodeActivityHook(body); ok || codex.IsPromptOrTurnEndHook(body) {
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
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &codexHookEvidence{expected: capture.Binding, owner: capture.Owner, main: incarnation,
		observedAt: capture.ObservedAtMs, mode: core.ResumeRuntimeEmbedded}, nil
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
	if scope, present := channel.ReadCodexHookScope(app.caller.lookup); present {
		return app.runSharedCodexLifecycle(ctx, root, scope, event)
	}
	claim, probe, failure := app.caller.observe(ctx)
	if failure != nil {
		if failure.Code == "PANE_NOT_FOUND" {
			return codexHookReport{}
		}
		return hookReport{}
	}

	store := app.store
	if store == nil {
		current, err := openExistingHookStore(ctx, root)
		if err != nil {
			return codexHookReport{}
		}
		if current == nil {
			return hookReport{}
		}
		defer current.Close()
		store = current
	}
	observer := runtime.Observer{Process: process.Runner{}}
	evidence, err := prepareCodexHook(ctx, store, launch, claim, probe, observer, os.Getpid(), event)
	if err != nil {
		return codexHookReport{}
	}
	if evidence != nil && commitCodexHook(ctx, store, event, *evidence) != nil {
		return codexHookReport{}
	}
	return hookReport{}
}

func commitCodexHook(ctx context.Context, store ports.Store, event codex.LifecycleHook, evidence codexHookEvidence) error {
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
		// NOT PORTED (GO2-09): turn and continuation kinds.
		return nil
	}
	var model string
	if event.Model != nil {
		model = *event.Model
	}
	return store.Write(ctx, func(tx ports.StoreTx) error {
		_, err := tx.Bindings().ObserveCodexHook(ports.CodexHookObservation{
			Expected: evidence.expected, Owner: evidence.owner, Runtime: evidence.main,
			Session: event.Session, Model: model, Kind: kind,
			Mode: evidence.mode, ObservedAtMs: evidence.observedAt,
		})
		return err
	})
}
