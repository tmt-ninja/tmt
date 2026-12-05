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
	var text string
	err := app.withCodexHookEvidence(ctx, root, launch, codex.LifecycleHook{Session: event.Session}, event.Kind == codex.HookTurnStarted, process.Runner{},
		func(store ports.Store, evidence codexHookEvidence) error {
			if event.Kind == codex.HookTurnStarted {
				target := managedPromptTarget{evidence.expected, evidence.probe, core.DriverCodex, event.Session}
				if evidence.mode == core.ResumeRuntimeEmbedded && awaitingManagedPrompt(evidence.expected, launch) {
					binding, err := app.continueManagedPrompt(ctx, root, store, target, evidence.main, evidence.observedAt,
						core.ResumeRuntimeEmbedded, ports.BindingRepo.ContinueCodexSession)
					if err != nil || binding == nil {
						return err
					}
					evidence.expected, target.binding = *binding, *binding
				}
				if !exactCodexActivitySession(evidence, event.Session) {
					return nil
				}
				observation := ports.CodexHookObservation{
					Expected: evidence.expected, Owner: evidence.owner, Runtime: evidence.main,
					Session: event.Session, Turn: event.Turn, Model: event.Model, Kind: core.CodexHookTurnStarted,
					Mode: evidence.mode, ObservedAtMs: evidence.observedAt, Prompt: event.Prompt,
				}
				context, committed, err := commitManagedPrompt(ctx, store, target,
					func() (string, error) {
						return renderPromptBoundary(ctx, root, store, target, observation.Prompt, &observation.KeepOwner)
					},
					func(repo ports.BindingRepo) (bool, error) { return repo.ObserveCodexHook(observation) })
				if committed {
					text = context
					noteHookWorkspace(ctx, evidence.expected.Server)
				}
				return err
			}
			committed, err := app.commitCodexActivity(ctx, root, store, evidence, event, activityOnly)
			// Native execute: an admitted main event, or a committed or
			// duplicate turn capture, names its server.
			if err == nil && committed {
				noteHookWorkspace(ctx, evidence.expected.Server)
			}
			return err
		})
	// Terminal callbacks, including main Interrupt, are quiet on refusal.
	if err != nil && event.Kind == codex.HookTurnStarted {
		return codexHookReport{}
	}
	return hookReport{context: text}
}

func (app application) commitCodexActivity(ctx context.Context, root home.Root, store ports.Store, evidence codexHookEvidence,
	event codex.ActivityHook, activityOnly bool,
) (bool, error) {
	if !exactCodexActivitySession(evidence, event.Session) {
		return false, nil
	}
	capture, ok := store.(ports.CaptureStore)
	if !ok {
		return false, errCodexHookUnavailable
	}
	prepared, err := prepareCodexTerminalCapture(ctx, capture, evidence, event, activityOnly)
	if err != nil || prepared == nil {
		return false, err
	}
	return app.publishPreparedProviderCapture(ctx, root, capture, *prepared)
}

func prepareCodexTerminalCapture(ctx context.Context, capture ports.CaptureStore, evidence codexHookEvidence,
	event codex.ActivityHook, activityOnly bool,
) (*core.HookCaptureEvent, error) {
	var model *string
	if event.Model != "" {
		model = &event.Model
	}
	final := event.Final
	if activityOnly || event.Interrupted {
		final = nil
	}
	return capture.PrepareHookCapture(ctx, ports.HookCapturePreparation{
		Expected: evidence.expected, Owner: evidence.owner, Runtime: evidence.main,
		Driver: core.DriverCodex, ProviderSession: event.Session, Turn: &event.Turn, Model: model,
		Continuation: event.Kind == codex.HookContinuationEnded, Interrupted: event.Interrupted,
		Final: final, ObservedAtMs: evidence.observedAt,
	})
}

func exactCodexActivitySession(evidence codexHookEvidence, sessionID string) bool {
	session := evidence.expected.Session
	return session.RuntimeState == "running" && session.PlainProgram == nil && session.ProviderSessionID != nil &&
		*session.ProviderSessionID == sessionID && session.Runtime != nil && *session.Runtime == evidence.main &&
		session.LaunchOwner != nil && *session.LaunchOwner == evidence.owner
}
