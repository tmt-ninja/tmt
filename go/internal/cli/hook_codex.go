package cli

import (
	"context"
	"errors"
	"io"
	"os"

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
		switch event.Transition {
		case codex.HookStarted, codex.HookResumed, codex.HookEnded:
			return event, true, nil
		// NOT PORTED (GO2-09): cleared, compacted and forked callbacks.
		case codex.HookCleared, codex.HookCompacted, codex.HookForked:
			return codex.LifecycleHook{}, false, nil
		}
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
	if event.Transition == codex.HookEnded {
		session := capture.Binding.Session
		// An admitted thread is checked here so a stale End gets native's
		// diagnostic. Before admission, only the writer can see staged starts.
		if session.RuntimeState != "ended" && session.Runtime != nil && *session.Runtime == incarnation &&
			session.LaunchOwner != nil && *session.LaunchOwner == capture.Owner &&
			(session.ProviderSessionID == nil || *session.ProviderSessionID != event.Session) {
			return nil, errCodexHookUnavailable
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &codexHookEvidence{expected: capture.Binding, owner: capture.Owner, main: incarnation,
		observedAt: capture.ObservedAtMs}, nil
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
	default:
		// NOT PORTED (GO2-09): other lifecycle and turn kinds.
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
			Mode: core.ResumeRuntimeEmbedded, ObservedAtMs: evidence.observedAt,
		})
		return err
	})
}
