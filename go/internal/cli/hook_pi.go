package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/api"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/pi"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func (app application) runPiHook(ctx context.Context, root home.Root, body []byte, launch *hookCoordinates, activityOnly bool) output.Report {
	event, report := decodePiHookReport(body)
	activity := piUIActivity(event)
	if report.unavailable || (event.Transition == "" && activity == "" && event.Kind != pi.HookBeforeAgent && event.Turn == nil) {
		return report
	}
	claim, probe, failure := app.observePiCaller(ctx, root)
	if failure != nil {
		return piHookReport{unavailable: failure.Code == "PANE_NOT_FOUND"}
	}
	store := app.store
	if store == nil {
		current, err := openExistingHookStore(ctx, root)
		if err != nil || current == nil {
			return piHookReport{unavailable: err != nil}
		}
		defer current.Close()
		store = current
	}
	if event.Turn == nil {
		app.drainProviderSnapshot(ctx, root, store)
	}
	observer := runtime.Observer{Process: process.Runner{}}
	context, err := app.observePiHook(ctx, root, store, observer, claim, probe, event, activity, activityOnly, os.Getpid(), launch)
	if err == nil && context == "" && launch == nil && event.Transition != "" && core.PiHookKind(event.Transition) != core.PiHookEnded {
		var failed bool
		var rebound *core.EndpointProbe
		context, failed, rebound = app.unboundStartContext(ctx, root, "pi", &hookCallerObservation{claim: claim, probe: probe}, event.Session, false)
		if failed {
			return piHookReport{unavailable: true}
		}
		if rebound != nil {
			// Native continues as Bound with the ordinary start admission.
			context, err = app.observePiHook(ctx, root, store, observer, claim, *rebound, event, activity, activityOnly, os.Getpid(), launch)
		}
	}
	return piHookReport{hookReport: hookReport{context: context}, unavailable: err != nil}
}

var errPiContextUnavailable = errors.New("pi lifecycle context unavailable")

// observePiCaller observes a Pi callback on its built-in member or, without
// one, on tmux.
func (app application) observePiCaller(ctx context.Context, root home.Root) (callerClaim, core.EndpointProbe, *output.Failure) {
	if claim, probe, failure, builtin := app.observeVerifiedHookCaller(ctx, root); builtin {
		return claim, probe, failure
	}
	return app.caller.observeHook(ctx)
}

func (app application) observePiHook(ctx context.Context, root home.Root, store ports.Store, observer runtime.Observer, claim callerClaim,
	probe core.EndpointProbe, event pi.Hook, activity ports.PiActivityKind, activityOnly bool, caller int, launch *hookCoordinates,
) (string, error) {
	key := core.EndpointKey{Host: probe.Server.Host, ServerID: probe.Server.ID, PaneID: claim.pane.PaneID}
	var target *ports.PiHookTarget
	var identity *core.Identity
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		target, err = tx.Bindings().ReadPiHookTarget(key)
		if err != nil || target == nil {
			return err
		}
		identity, err = tx.Identities().FindByID(target.Binding.IdentityID)
		if err != nil || identity == nil || event.Turn == nil || event.Turn.Interrupted || event.Turn.Final != nil || activityOnly {
			return err
		}
		// Native verifies the remembered provider coordinates before any
		// legacy transcript read. Capture preparation still rechecks the fence.
		remembered, err := tx.Bindings().ReadRuntimeDisplay(identity.ID)
		if err != nil || remembered == nil || remembered.Driver != "pi" || remembered.Mode != "default" || remembered.Session != event.Session {
			target = nil
		}
		return err
	})
	if err != nil || target == nil || identity == nil {
		return "", err
	}
	binding := target.Binding
	var owner *core.ProcessIncarnation
	var proved runtime.Incarnation
	if launch == nil {
		proved, err = observer.ProvePiHook(ctx, *identity, binding, probe, caller)
	} else {
		if launch.IdentityID != binding.IdentityID || launch.BindingID != binding.ID {
			return "", nil
		}
		// The scope's owner token is opaque (validScopeOwner); one no live
		// process can match is an unproved owner, which native's owner proof
		// refuses as the callback's Err, like ProveManagedPiHook below.
		if !validHookIncarnation(launch.Owner) {
			return "", errPiContextUnavailable
		}
		owner = &launch.Owner
		principal := runtime.Incarnation{PID: int(owner.PID), Start: owner.StartIdentity}
		proved, err = observer.ProveManagedPiHook(ctx, *identity, binding, probe, caller, principal)
	}
	if err != nil || !proved.Valid() {
		return "", err
	}
	candidate := core.ProcessIncarnation{PID: uint64(proved.PID), StartIdentity: proved.Start}
	if activity != "" || event.Kind == pi.HookBeforeAgent || event.Turn != nil {
		session := binding.Session
		if session.RuntimeState != "running" || !samePiHookOwner(session.LaunchOwner, owner) || session.Runtime == nil || *session.Runtime != candidate ||
			session.ProviderSessionID == nil || *session.ProviderSessionID != event.Session {
			return "", nil
		}
		if event.Turn != nil {
			return "", app.capturePiSettled(ctx, root, store, *target, owner, candidate, event, activityOnly)
		}
		if event.Kind == pi.HookBeforeAgent {
			if snapshot, err := storage.ReadCallerContext(ctx, root, key, hookNowMs()); err == nil && snapshot != nil {
				noteOwedStartText(ctx, root, *snapshot, probe, event.Session)
			}
			return "", observePiPrompt(ctx, root, store, *target, owner, candidate, event)
		}
		var observed bool
		err := hookCommit(ctx, store, func(tx ports.StoreTx) error {
			var err error
			observed, err = tx.Bindings().ObservePiActivity(ports.PiActivityObservation{
				Expected: binding, PreferencesFingerprint: target.PreferencesFingerprint, Owner: owner, Runtime: candidate,
				Session: event.Session, Model: event.Model, Kind: activity, InitialPrompt: event.InitialPrompt,
				ObservedAtMs: uint64(time.Now().UnixMilli()),
			})
			return err
		})
		if err == nil && observed {
			noteHookWorkspace(ctx, binding.Server)
		}
		return "", err
	}
	kind := core.PiHookKind(event.Transition)
	incumbent := ports.PiIncumbentUnproved
	if previous := binding.Session.Runtime; previous != nil && *previous != candidate {
		if owner != nil {
			return "", nil
		}
		switch kind {
		case core.PiHookStarted, core.PiHookResumed, core.PiHookForked:
			if candidate.PID == binding.PanePID {
				return "", nil
			}
		default:
			return "", nil
		}
		incumbent = observer.ObservePiIncumbent(ctx, *previous)
		if incumbent == ports.PiIncumbentUnproved {
			return "", nil
		}
		// Native rechecks that the candidate is still the pane's movable
		// main process after observing the incumbent.
		fresh, err := observer.ProvePiHook(ctx, *identity, binding, probe, caller)
		if err != nil || !fresh.Same(proved) {
			return "", err
		}
	}
	if kind != core.PiHookEnded {
		// No later event repeats a start, so it waits for another writer as
		// long as the work budget allows.
		ctx = storage.WithHookWriterReserve(ctx, hookCommitReserve)
	}
	var committed, refused bool
	err = hookCommit(ctx, store, func(tx ports.StoreTx) error {
		var err error
		committed, err = tx.Bindings().ObservePiHook(ports.PiHookObservation{
			Expected: binding, PreferencesFingerprint: target.PreferencesFingerprint,
			Owner: owner, Runtime: candidate, Session: event.Session, Model: event.Model, Kind: kind,
			StartupInput: launch != nil && launch.StartupInput, StartupReady: event.StartupReady, IncumbentEvidence: incumbent,
			ObservedAtMs: uint64(time.Now().UnixMilli()),
		})
		err = oweStartText(tx, binding.ID, candidate, committed && kind != core.PiHookEnded, err)
		if err != nil || !committed || kind == core.PiHookEnded || owner != nil ||
			binding.Session.RuntimeState != "unknown" || binding.Session.Runtime != nil || binding.Session.PlainProgram != nil {
			return err
		}
		// A remembered bound start can commit a diagnostic with no session
		// admission. Read its outcome in the same writer before rendering.
		current, err := tx.Bindings().FindByIdentity(binding.IdentityID)
		refused = current != nil && current.ID == binding.ID && current.Session.Runtime == nil && current.Session.StartRefusal != nil
		return err
	})
	if err != nil || !committed {
		return "", err
	}
	if refused {
		return "", errPiContextUnavailable
	}
	noteHookWorkspace(ctx, binding.Server)
	var context string
	if kind != core.PiHookEnded {
		var available bool
		if context, available = hookStartContext(ctx, root, binding, event.Session, probe, false); !available {
			err = errPiContextUnavailable
		}
	}
	app.refreshHookPaneBadge(ctx, root, binding)
	return context, err
}

func (app application) capturePiSettled(ctx context.Context, root home.Root, store ports.Store,
	target ports.PiHookTarget, owner *core.ProcessIncarnation, candidate core.ProcessIncarnation, event pi.Hook, activityOnly bool,
) error {
	capture, ok := store.(ports.CaptureStore)
	if !ok {
		return nil
	}
	usageAllowed := !event.Turn.Interrupted && !activityOnly && usage.PerLaunchAllowed(root, "pi")
	input := piSettledPreparation(target, candidate, event, activityOnly, usageAllowed, hookNowMs())
	if input.FollowUp.Usage && input.Final == nil {
		input.Final = pi.ReadLegacyFinal(ctx, event.Session, event.SourcePath)
	}
	if owner != nil {
		input.Owner = *owner
	}
	prepared, err := capture.PrepareHookCapture(ctx, input)
	if err != nil || prepared == nil {
		return err
	}
	// The settled turn's commit is guarded like native commit_observation.
	if !hookCommitAllowed(ctx) {
		return errHookCommitBudget
	}
	// Native observe_turn: a committed or duplicate capture names its server.
	captured, err := app.publishPreparedProviderCapture(ctx, root, capture, *prepared)
	if err == nil && captured {
		noteHookWorkspace(ctx, target.Binding.Server)
	}
	return err
}

func piSettledPreparation(target ports.PiHookTarget, candidate core.ProcessIncarnation, event pi.Hook,
	activityOnly, usageAllowed bool, now uint64,
) ports.HookCapturePreparation {
	input := ports.HookCapturePreparation{
		Expected: target.Binding, CaptureSelectionFingerprint: target.CaptureSelectionFingerprint,
		Runtime: candidate, Driver: "pi", ProviderSession: event.Session,
		Interrupted: event.Turn.Interrupted, ObservedAtMs: now,
	}
	if event.Model != "" {
		input.Model = &event.Model
	}
	if !input.Interrupted {
		input.FollowUp = core.HookCaptureFollowUp{Usage: usageAllowed && !activityOnly, Transcript: event.SourcePath}
		if !activityOnly {
			input.Final = event.Turn.Final
		}
	}
	return input
}

func samePiHookOwner(stored, observed *core.ProcessIncarnation) bool {
	if stored == nil || observed == nil {
		return stored == nil && observed == nil
	}
	return *stored == *observed
}

// Main prompt admission keeps correlation and the capture boundary in the same writer.
func observePiPrompt(ctx context.Context, root home.Root, store ports.Store, target ports.PiHookTarget,
	owner *core.ProcessIncarnation, candidate core.ProcessIncarnation, event pi.Hook,
) error {
	observation := ports.PiPromptObservation{
		Expected: target.Binding, PreferencesFingerprint: target.PreferencesFingerprint,
		Owner: owner, Runtime: candidate, Session: event.Session, Model: event.Model,
		ObservedAtMs: uint64(time.Now().UnixMilli()),
	}
	if event.Prompt != "" {
		observation.Prompt = &event.Prompt
		if core.HasKeepPromptPrefix(event.Prompt) {
			setting, err := configuredUserNameResolver(root)()
			if err == nil {
				if person, err := api.ReadConfiguredPerson(ctx, store, setting); err == nil && person != nil {
					observation.KeepOwner = &person.ID
				}
			}
		}
	}
	var observed bool
	err := hookCommit(promptWriter(ctx), store, func(tx ports.StoreTx) error {
		var err error
		observed, err = tx.Bindings().ObservePiPrompt(observation)
		return err
	})
	if err == nil && observed {
		noteHookWorkspace(ctx, target.Binding.Server)
	}
	return err
}

// The UI prompt boundary carries no turn ID. Main prompt and settled events
// retain their separate capture paths, and standalone model selection writes nothing.
func piUIActivity(event pi.Hook) ports.PiActivityKind {
	switch event.Kind {
	case pi.HookPromptStart:
		return ports.PiActivityInputPrompt
	case pi.HookPromptEnd:
		if event.Activity == pi.HookTurnEnded {
			return ports.PiActivityTurnEnded
		}
		return ports.PiActivityToolFinished
	default:
		return ""
	}
}

type piHookReport struct {
	hookReport
	unavailable bool
}

// Pi's empty hook output is "{}" (native drivers/pi.rs empty_hook_output).
func (report piHookReport) Human(w io.Writer) error {
	if report.context != "" {
		return report.hookReport.Human(w)
	}
	_, err := io.WriteString(w, "{}")
	return err
}

func (report piHookReport) HumanDiagnostic(w io.Writer) error {
	if report.unavailable {
		return (codexHookReport{}).Human(w)
	}
	return nil
}

// decodePiHookReport is the provider-facing fail-open boundary. Verified
// observations can replace the empty context only after exact admission.
func decodePiHookReport(body []byte) (pi.Hook, piHookReport) {
	hook, ok := pi.DecodeHook(body)
	return hook, piHookReport{unavailable: !ok}
}
