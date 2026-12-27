package cli

import (
	"context"
	"errors"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func independentCodexLocatorsAbsent(lookup func(string) (string, bool)) bool {
	_, nativeLaunch := lookup("TMT_LAUNCH_OBSERVATION")
	_, isolatedLaunch := lookup("TMT_GO_HOOK_LAUNCH")
	_, channelScope := channel.ReadCodexHookScope(lookup)
	return !nativeLaunch && !isolatedLaunch && !channelScope
}

func (app application) withIndependentCodex(ctx context.Context, root home.Root, selection *string, use independentHookUse) (output.Report, bool) {
	if !app.independentCallerHasHost(ctx, root) || !independentCodexLocatorsAbsent(app.caller.lookup) {
		return hookReport{}, false
	}
	observed, err := (runtime.Observer{Process: process.Runner{}}).ObserveCodexDigestHost(ctx, os.Getpid())
	if err != nil || observed.Kind != runtime.CodexDigestHostIndependent {
		return hookReport{}, false
	}
	return app.withIndependentTmuxHook(ctx, root, "codex", selection, func(pid int) bool { return pid == observed.PID }, use)
}

func (app application) runIndependentCodexPrompt(ctx context.Context, root home.Root, prompt codex.ActivityHook) (output.Report, bool) {
	return app.withIndependentCodex(ctx, root, nil, func(store ports.Store, current *core.ResumeSnapshot,
		probe core.EndpointProbe, incarnation core.ProcessIncarnation, read func() (*core.ResumeSnapshot, error),
	) output.Report {
		current = admitIndependentHookKey(promptWriter(ctx), root, store, current, incarnation, core.DriverCodex, prompt.Session, read)
		if current == nil {
			return hookReport{}
		}
		binding := *current.PriorBinding
		target := managedPromptTarget{binding: binding, probe: probe, driver: core.DriverCodex, session: prompt.Session}
		event := ports.CodexHookObservation{Expected: binding, Runtime: incarnation, Session: prompt.Session,
			Turn: prompt.Turn, Model: prompt.Model, Prompt: prompt.Prompt, Kind: core.CodexHookTurnStarted,
			Mode: core.ResumeRuntimeEmbedded, ObservedAtMs: hookNowMs()}
		text, published, err := commitManagedPrompt(ctx, store, target, event.Prompt,
			func() (string, error) {
				return renderPromptBoundary(ctx, root, store, target, event.Prompt, &event.KeepOwner)
			},
			func(repo ports.BindingRepo) (bool, error) { return repo.ObserveCodexHook(event) })
		if err != nil {
			return codexHookReport{}
		}
		if published {
			noteHookWorkspace(ctx, binding.Server)
		}
		return hookReport{context: text}
	})
}

// independentCodexRunningStart handles an already-running embedded key.
// Native drivers/codex.rs:199–242 lets Clear and Resume name a successor
// before End; Fork uses Admit and must name the current thread.
func (app application) independentCodexRunningStart(ctx context.Context, root home.Root, event codex.LifecycleHook,
	declined *bool,
) independentHookUse {
	return func(store ports.Store, current *core.ResumeSnapshot, probe core.EndpointProbe, incarnation core.ProcessIncarnation,
		read func() (*core.ResumeSnapshot, error),
	) output.Report {
		if report, handled := app.replaceIndependentCodexRuntime(ctx, root, store, current, probe, incarnation, event); handled {
			return report
		}
		state := current.PriorBinding.Session
		if state.RuntimeState != "running" ||
			!matchesIndependentRememberedKey(current, incarnation, core.DriverCodex, core.ResumeRuntimeEmbedded) {
			if event.Transition == codex.HookResumed {
				use := app.independentResumedFirstKey(ctx, root, core.DriverCodex, core.ResumeRuntimeEmbedded,
					event.Session, event.Model, declined, codexHookReport{})
				return use(store, current, probe, incarnation, read)
			}
			*declined = true
			return hookReport{}
		}
		next, ok := state.ProposeCodex(incarnation, event.Session, core.LaunchTransition(event.Transition), true)
		if !ok {
			recordIndependentRefusal(ctx, store, current, core.DriverCodex, event.Session, ports.StartRefusalAdmissionRefused)
			return codexHookReport{}
		}
		next.StartRefusal = nil
		return app.commitIndependentStart(ctx, root, store, current, probe, core.DriverCodex, core.ResumeRuntimeEmbedded,
			event.Session, event.Model, next)
	}
}

// replaceIndependentRuntime is the different-incarnation start proposal of
// native drivers/claude.rs:83-91 and drivers/codex.rs:227-242. The live
// non-main supersession proof is separate; this path requires Gone or exact
// Alive after the recorded End. A finished launch's binding is replaced the
// same way: Admit of another process drops its launch owner.
func (app application) replaceIndependentRuntime(ctx context.Context, root home.Root, store ports.Store,
	current *core.ResumeSnapshot, probe core.EndpointProbe, incoming core.ProcessIncarnation, driver core.DriverName,
	mode core.ResumeRuntimeMode, session string, model *string, transition core.LaunchTransition, failed output.Report,
) (output.Report, bool) {
	state := current.PriorBinding.Session
	if state.Runtime == nil || *state.Runtime == incoming {
		return nil, false
	}
	remembered := *current
	if launchOwned(state) {
		remembered.PriorBinding = new(*current.PriorBinding)
		remembered.PriorBinding.Session.LaunchOwner = nil
	}
	if !matchesIndependentRememberedKey(&remembered, *state.Runtime, driver, mode) {
		return nil, false
	}
	previous := storedRuntimeLiveness(ctx, *state.Runtime)
	if reason, refused := callerStartRefusal(ctx, current, driver, incoming, previous); refused {
		recordIndependentRefusal(ctx, store, current, driver, session, reason)
		return failed, true
	}
	ended := state.LastTransition != nil && *state.LastTransition == string(core.LaunchTransitionEnded)
	if previous == livenessGone || previous == livenessAlive && ended {
		next, ok := state.Admit(incoming, &session, transition)
		if ok {
			return app.commitIndependentStart(ctx, root, store, current, probe, driver, mode, session, model, next), true
		}
	}
	recordIndependentRefusal(ctx, store, current, driver, session, ports.StartRefusalAdmissionRefused)
	return failed, true
}

func (app application) replaceIndependentCodexRuntime(ctx context.Context, root home.Root, store ports.Store,
	current *core.ResumeSnapshot, probe core.EndpointProbe, incoming core.ProcessIncarnation, event codex.LifecycleHook,
) (output.Report, bool) {
	return app.replaceIndependentRuntime(ctx, root, store, current, probe, incoming, core.DriverCodex,
		core.ResumeRuntimeEmbedded, event.Session, event.Model, core.LaunchTransition(event.Transition), codexHookReport{})
}

func (app application) runIndependentCodexLifecycle(ctx context.Context, root home.Root, event codex.LifecycleHook) (output.Report, bool) {
	return app.withIndependentCodex(ctx, root, nil, app.independentCodexLifecycle(ctx, root, event))
}

func (app application) independentCodexLifecycle(ctx context.Context, root home.Root, event codex.LifecycleHook) independentHookUse {
	return func(store ports.Store, current *core.ResumeSnapshot,
		probe core.EndpointProbe, incarnation core.ProcessIncarnation, read func() (*core.ResumeSnapshot, error),
	) output.Report {
		starting := event.Transition == codex.HookStarted
		if starting {
			if report, handled := app.replaceIndependentCodexRuntime(ctx, root, store, current, probe, incarnation, event); handled {
				return report
			}
			if refuseIndependentStart(ctx, store, current, core.DriverCodex, incarnation, event.Session) {
				return codexHookReport{}
			}
		}
		// Native drivers/codex.rs:235–242 admits a proved starting key
		// even when the ownerless binding has no prior runtime.
		if starting && unadmittedHookKey(current) {
			current = admitIndependentHookKey(ctx, root, store, current, incarnation, core.DriverCodex, event.Session, read)
			if current == nil {
				return hookReport{}
			}
		}
		binding := *current.PriorBinding
		state := binding.Session
		if starting && event.Transition == codex.HookStarted && state.PlainProgram != nil &&
			state.Runtime != nil && *state.Runtime == incarnation {
			// Native refused_start (provider_hook_command.rs:2097-2106): a plain
			// program is not a session; Codex starting in its own process is
			// admitted, clearing the program and keeping its launch owner.
			next, ok := state.ProposeCodex(incarnation, event.Session, core.LaunchTransitionStarted, true)
			if !ok {
				return codexHookReport{}
			}
			var committed bool
			if err := hookCommit(ctx, store, func(tx ports.StoreTx) error {
				var err error
				committed, err = tx.Bindings().CommitIndependentSession(ports.IndependentSessionCommit{
					Expected: binding, Fence: current.Fence, Next: next, Driver: core.DriverCodex,
					Mode: core.ResumeRuntimeEmbedded, ProviderSession: event.Session, Model: event.Model,
					ObservedAtMs: hookNowMs(),
				})
				return oweStartText(tx, binding.ID, incarnation, committed, err)
			}); err != nil || !committed || associateStartedPreset(ctx, store, binding, next) != nil {
				return codexHookReport{}
			}
			app.refreshHookPaneBadge(ctx, root, binding)
			noteHookWorkspace(ctx, binding.Server)
			text, available := hookStartContextTextWithSession(ctx, root, binding, event.Session, probe, false, &next)
			if !available {
				return codexHookReport{}
			}
			return hookReport{context: encodeHookContext(text)}
		}
		if starting {
			if report, handled := app.independentTurnover(ctx, root, store, current, probe, incarnation,
				core.DriverCodex, core.ResumeRuntimeEmbedded, event.Session, event.Model, core.LaunchTransitionStarted); handled {
				return report
			}
		}
		if event.Transition == codex.HookEnded &&
			staleIndependentSessionEnd(current, incarnation, core.DriverCodex, core.ResumeRuntimeEmbedded, event.Session) {
			return codexHookReport{}
		}
		if starting && refusedIndependentAdmission(ctx, store, current, core.DriverCodex, incarnation, event.Session) {
			return codexHookReport{}
		}
		if state.PlainProgram != nil || state.Runtime == nil || *state.Runtime != incarnation ||
			state.ProviderSessionID == nil || *state.ProviderSessionID != event.Session {
			return hookReport{}
		}
		transition := core.LaunchTransition(event.Transition)
		next, ok := state.ProposeCodex(incarnation, event.Session, transition, starting)
		if !ok || starting && state.RuntimeState != "running" {
			return codexHookReport{}
		}
		now := hookNowMs()
		var committed bool
		err := hookCommit(ctx, store, func(tx ports.StoreTx) error {
			var err error
			committed, err = tx.Bindings().ObserveIndependentCodexLifecycle(ports.IndependentCodexLifecycle{
				Expected: binding, Fence: current.Fence, Runtime: incarnation, ProviderSession: event.Session,
				Transition: transition, Model: event.Model, ObservedAtMs: now,
			})
			return oweStartText(tx, binding.ID, incarnation, committed && starting, err)
		})
		if err != nil || !committed {
			return codexHookReport{}
		}
		app.refreshHookPaneBadge(ctx, root, binding)
		noteHookWorkspace(ctx, binding.Server)
		if !starting {
			return hookReport{}
		}
		next.StartRefusal = nil
		text, available := hookStartContextTextWithSession(ctx, root, binding, event.Session, probe, false, &next)
		if !available {
			return codexHookReport{}
		}
		return hookReport{context: encodeHookContext(text)}
	}
}

// observeIndependentCodexUsageStop queues the usage-only event of an
// independent Codex Stop that named no turn. Without consent nothing is
// prepared; the capture is never admitted and Idle is never recorded.
func (app application) observeIndependentCodexUsageStop(ctx context.Context, root home.Root, session string, transcript *string) {
	if !codex.UsageConsented(root) {
		return
	}
	var selection string
	app.withIndependentCodex(ctx, root, &selection, func(store ports.Store, current *core.ResumeSnapshot,
		_ core.EndpointProbe, incarnation core.ProcessIncarnation, read func() (*core.ResumeSnapshot, error),
	) output.Report {
		capture, ok := store.(ports.CaptureStore)
		if !ok || current == nil || current.PriorBinding == nil || !hookCommitAllowed(ctx) {
			return hookReport{}
		}
		preparation := ports.HookCapturePreparation{
			Expected: *current.PriorBinding, Runtime: incarnation, Driver: core.DriverCodex, ProviderSession: session,
			FollowUp: turnEndFollowUp(true, transcript), UsageOnly: true, ObservedAtMs: hookNowMs(),
			CaptureSelectionFingerprint: selection,
		}
		event, err := capture.PrepareHookCapture(ctx, preparation)
		if err != nil {
			noteHookFailure(ctx)
		} else if event != nil {
			// With no activity native skips the direct capture of an
			// unavailable queue (:586-592) and still samples usage (:619-623).
			settleUsageOnlyPublication(ctx, *event,
				func(ctx context.Context, event core.HookCaptureEvent) (core.HookPublication, error) {
					return app.publishHookCapture(ctx, root, event)
				}, func(ctx context.Context, event core.HookCaptureEvent) { directUsageOnlyHook(ctx, root, event) })
		}
		return hookReport{}
	})
}

func (app application) observeIndependentCodexStop(ctx context.Context, root home.Root, stop codex.ActivityHook) bool {
	var selection string
	_, handled := app.withIndependentCodex(ctx, root, &selection, func(store ports.Store, current *core.ResumeSnapshot,
		_ core.EndpointProbe, incarnation core.ProcessIncarnation, read func() (*core.ResumeSnapshot, error),
	) output.Report {
		capture, ok := store.(ports.CaptureStore)
		if !ok {
			return hookReport{}
		}
		current = admitIndependentHookKey(ctx, root, store, current, incarnation, core.DriverCodex, stop.Session, read)
		if current == nil || !hookCommitAllowed(ctx) {
			return hookReport{}
		}
		var model *string
		if stop.Model != "" {
			model = &stop.Model
		}
		preparation := ports.HookCapturePreparation{
			Expected: *current.PriorBinding, Runtime: incarnation, Driver: core.DriverCodex, ProviderSession: stop.Session,
			Turn: &stop.Turn, Model: model, Continuation: stop.Kind == codex.HookContinuationEnded,
			Interrupted: stop.Interrupted, Final: stop.Final, ObservedAtMs: hookNowMs(), CaptureSelectionFingerprint: selection,
		}
		// Native observe_turn queues the consented usage follow-up with the
		// turn end (provider_hook_command.rs:504-507, :537-541).
		preparation.FollowUp = turnEndFollowUp(!stop.Interrupted && codex.UsageConsented(root), stop.Transcript)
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
				context, committed, err := commitManagedPrompt(ctx, store, target, observation.Prompt,
					func() (string, error) {
						text, err := renderPromptBoundary(ctx, root, store, target, observation.Prompt, &observation.KeepOwner)
						if err == nil {
							observation.Usage = promptUsageSample(ctx, root, store, target.binding, core.DriverCodex, event.Session,
								event.Transcript, observation.Prompt != nil, codex.CollectQueuedUsage, nil)
						}
						return text, err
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
	// Native observe_turn: the full, uninterrupted turn end carries the
	// consented usage follow-up (provider_hook_command.rs:400-403, :504-507,
	// :537-541).
	usage := !activityOnly && !event.Interrupted && codex.UsageConsented(root)
	prepared, err := prepareCodexTerminalCapture(ctx, capture, evidence, event, usage)
	if err != nil || prepared == nil {
		return false, err
	}
	return app.publishPreparedProviderCapture(ctx, root, capture, *prepared)
}

func prepareCodexTerminalCapture(ctx context.Context, capture ports.CaptureStore, evidence codexHookEvidence,
	event codex.ActivityHook, usage bool,
) (*core.HookCaptureEvent, error) {
	var model *string
	if event.Model != "" {
		model = &event.Model
	}
	final := event.Final
	// The launch observer owns final capture when setup has no Stop observer.
	if event.Interrupted {
		final = nil
	}
	preparation := ports.HookCapturePreparation{
		Expected: evidence.expected, Owner: evidence.owner, Runtime: evidence.main,
		Driver: core.DriverCodex, ProviderSession: event.Session, Turn: &event.Turn, Model: model,
		Continuation: event.Kind == codex.HookContinuationEnded, Interrupted: event.Interrupted,
		Final: final, ObservedAtMs: evidence.observedAt,
	}
	preparation.FollowUp = turnEndFollowUp(usage, event.Transcript)
	return capture.PrepareHookCapture(ctx, preparation)
}

func exactCodexActivitySession(evidence codexHookEvidence, sessionID string) bool {
	session := evidence.expected.Session
	return session.RuntimeState == "running" && session.PlainProgram == nil && session.ProviderSessionID != nil &&
		*session.ProviderSessionID == sessionID && session.Runtime != nil && *session.Runtime == evidence.main &&
		session.LaunchOwner != nil && *session.LaunchOwner == evidence.owner
}

// observeLaunchedCodexUsageStop is the launched half of the usage-only
// Stop: the launch's evidence is proved as for its ordinary turn end, and
// without consent nothing is prepared.
func (app application) observeLaunchedCodexUsageStop(ctx context.Context, root home.Root, launch *hookCoordinates,
	session string, transcript *string,
) {
	if !codex.UsageConsented(root) {
		return
	}
	_ = app.withCodexHookEvidence(ctx, root, launch, codex.LifecycleHook{Session: session}, false, process.Runner{},
		func(store ports.Store, evidence codexHookEvidence) error {
			if capture, ok := store.(ports.CaptureStore); ok && hookCommitAllowed(ctx) {
				queueLaunchedCodexUsageStop(ctx, capture, evidence, session, transcript,
					func(ctx context.Context, event core.HookCaptureEvent) (core.HookPublication, error) {
						return app.publishHookCapture(ctx, root, event)
					}, func(ctx context.Context, event core.HookCaptureEvent) { directUsageOnlyHook(ctx, root, event) })
			}
			return nil
		})
}

// queueLaunchedCodexUsageStop is native observe_turn for a launched Codex
// Stop that named no turn (provider_hook_command.rs :510-518, :537-541,
// :559-561): with the launch's proved evidence it prepares the usage-only
// event and queues it; nothing is captured directly.
func queueLaunchedCodexUsageStop(ctx context.Context, capture ports.CaptureStore, evidence codexHookEvidence,
	session string, transcript *string, publish func(context.Context, core.HookCaptureEvent) (core.HookPublication, error),
	direct func(context.Context, core.HookCaptureEvent),
) {
	if !exactCodexActivitySession(evidence, session) {
		return
	}
	event, err := capture.PrepareHookCapture(ctx, ports.HookCapturePreparation{
		Expected: evidence.expected, Owner: evidence.owner, Runtime: evidence.main, Driver: core.DriverCodex,
		ProviderSession: session, ObservedAtMs: evidence.observedAt, UsageOnly: true,
		FollowUp: turnEndFollowUp(true, transcript),
	})
	if err != nil {
		noteHookFailure(ctx)
		return
	}
	if event == nil {
		return
	}
	settleUsageOnlyPublication(ctx, *event, publish, direct)
}

// settleUsageOnlyPublication queues a usage-only event. Native's unavailable
// arm is no failure (:583-623): nothing is captured for no activity, the
// usage follow-up runs without a receipt and the callback succeeds. Every
// other unpublished answer fails the hook (:625-628) and reads nothing.
func settleUsageOnlyPublication(ctx context.Context, event core.HookCaptureEvent,
	publish func(context.Context, core.HookCaptureEvent) (core.HookPublication, error),
	direct func(context.Context, core.HookCaptureEvent),
) {
	publication, err := publish(ctx, event)
	switch {
	case err == nil:
	// Only a definitely unpublished event on an unavailable queue: an
	// append of unknown outcome never authorizes a direct read, as
	// settlePreparedProviderCapture.
	case publication.Status == core.HookPublicationUnpublished && errors.Is(err, storage.ErrHookQueueUnavailable):
		direct(ctx, event)
	default:
		noteHookFailure(ctx)
	}
}
