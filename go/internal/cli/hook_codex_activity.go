package cli

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func (app application) runCodexActivity(ctx context.Context, root home.Root, launch *hookCoordinates,
	event codex.ActivityHook, activityOnly bool,
) output.Report {
	if activityOnly && event.Kind != codex.HookTurnStarted && codex.HasSetupStopObserver() {
		return hookReport{}
	}
	err := app.withCodexHookEvidence(ctx, root, launch, codex.LifecycleHook{Session: event.Session}, process.Runner{},
		func(store ports.Store, evidence codexHookEvidence) error {
			return commitCodexActivity(ctx, store, evidence, event, activityOnly)
		})
	// Terminal callbacks, including main Interrupt, are quiet on refusal.
	if err != nil && event.Kind == codex.HookTurnStarted {
		return codexHookReport{}
	}
	return hookReport{}
}

func commitCodexActivity(ctx context.Context, store ports.Store, evidence codexHookEvidence,
	event codex.ActivityHook, activityOnly bool,
) error {
	if !exactCodexActivitySession(evidence, event.Session) {
		return nil
	}
	if event.Kind == codex.HookTurnStarted {
		return store.Write(ctx, func(tx ports.StoreTx) error {
			_, err := tx.Bindings().ObserveCodexHook(ports.CodexHookObservation{
				Expected: evidence.expected, Owner: evidence.owner, Runtime: evidence.main,
				Session: event.Session, Turn: event.Turn, Model: event.Model, Kind: core.CodexHookTurnStarted,
				Mode: evidence.mode, ObservedAtMs: evidence.observedAt,
			})
			return err
		})
	}
	capture, ok := store.(ports.CaptureStore)
	if !ok {
		return errCodexHookUnavailable
	}
	var model *string
	if event.Model != "" {
		model = &event.Model
	}
	final := event.Final
	if activityOnly || event.Interrupted {
		final = nil
	}
	prepared, err := capture.PrepareHookCapture(ctx, ports.HookCapturePreparation{
		Expected: evidence.expected, Owner: evidence.owner, Runtime: evidence.main,
		Driver: core.DriverCodex, ProviderSession: event.Session, Turn: &event.Turn, Model: model,
		Continuation: event.Kind == codex.HookContinuationEnded, Interrupted: event.Interrupted,
		Final: final, ObservedAtMs: evidence.observedAt,
	})
	if err != nil || prepared == nil {
		return err
	}
	_, err = capture.CommitCapture(ctx, *prepared)
	return err
}

func exactCodexActivitySession(evidence codexHookEvidence, sessionID string) bool {
	session := evidence.expected.Session
	return session.RuntimeState == "running" && session.PlainProgram == nil && session.ProviderSessionID != nil &&
		*session.ProviderSessionID == sessionID && session.Runtime != nil && *session.Runtime == evidence.main &&
		session.LaunchOwner != nil && *session.LaunchOwner == evidence.owner
}
