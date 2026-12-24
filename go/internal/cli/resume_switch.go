package cli

import (
	"context"
	"errors"
	"io"
	"regexp"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// harnessName is native HarnessId::new: 1-64 bytes, a lowercase first byte,
// then lowercase letters, digits, '-' or '_'.
var harnessName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

// runResumeSwitch is native run.rs for resume --driver D in the identity's
// own pane: switch_driver::selection (launched(D) on a copy, storage
// ReadResumeDriver), select_command on D's record, move_session.rs:131-140
// (a same-pane switch only checks that the old runtime is gone), the handoff
// context as D's initial message (run.rs:463-470), the bind, then
// switch_driver::activate before the launch (run.rs:589).
func (app application) runResumeSwitch(ctx context.Context, root home.Root, inv invocation, bindings bindingCLI,
	store ports.Store, selection identitySelection, target moveTarget, closeStore func() error, stdout, stderr io.Writer,
) int {
	name := inv.options["driver"]
	request := switchRequestFrom(inv)
	// run_command.rs launch_failure: every refusal of a switch says what
	// happened to the old agent and keeps its own remedy, else suggests
	// inspecting the panes and retrying the same switch.
	effect := effectNotLaunched
	wrap := func(report *output.Failure, effect launchEffect) *output.Failure {
		return switchLaunchFailure(report, request, name, effect)
	}
	fail := func(report *output.Failure) int { return app.refuseLaunch(stdout, stderr, wrap(report, effect)) }
	if !harnessName.MatchString(name) {
		return fail(bindingFailure("RESUME_UNSUPPORTED", "Invalid driver name; no new agent was launched.", 1))
	}
	driver := core.DriverName(name)
	if failure := target.builtinDriverRefusal(driver); failure != nil {
		return fail(failure)
	}
	var choice *core.ResumeSnapshot
	var firstStart bool
	continues := false // the chosen driver's remembered session, not a new one
	for waited := true; waited; {
		err := store.Read(ctx, func(tx ports.StoreTx) error {
			identity, err := resolveResumeIdentity(tx, selection)
			if err != nil {
				return err
			}
			choice, err = tx.Bindings().ReadResumeDriver(identity.ID, driver)
			if err == nil && choice != nil && choice.Selected == nil && inv.has("operation") {
				// The first launch may have waited for sign-in without ever
				// opening a conversation. Do not invent an initial turn.
				current, readErr := tx.Bindings().ReadResume(identity.ID)
				if readErr != nil {
					return readErr
				}
				firstStart = current != nil && current.Selected == nil
			}
			return err
		})
		if err != nil {
			return fail(resumeDriverFailure(err))
		}
		if choice == nil {
			return fail(resumeConflict())
		}
		request.name = string(choice.Identity.Name)
		if continues = choice.Selected != nil && !inv.has("new"); !continues {
			break
		}
		var failure *output.Failure
		if waited, failure = bindings.awaitUnboundAgent(ctx, *choice, endingAgentLimit, switchRetry(request, name), stderr); failure != nil {
			return fail(failure)
		}
	}
	prior := choice.PriorBinding
	elsewhere := prior != nil && (prior.Server.Socket != target.socket || prior.PaneID != target.pane)
	// lost answers for a start that came first, else for the failure itself.
	checked := prior
	lost := func(failure *output.Failure) int {
		if other := bindings.startedInstead(ctx, choice.Identity.ID, checked); other != nil {
			if effect == effectOldStopped {
				other.Message = "The old agent was stopped. " + other.Message
			}
			return app.refuseLaunch(stdout, stderr, other)
		}
		return fail(failure)
	}
	var plan runPlan
	var failure *output.Failure
	switch {
	case choice.Selected == nil:
		plan, failure = app.prepareSwitchRelaunch(ctx, root, inv, bindings, choice, request, name, stderr)
	case inv.has("new"):
		// The remembered record stays until the new session's start replaces it.
		plan, _, failure = app.prepareFreshResume(ctx, root, store, inv, choice, stderr)
	default:
		plan, failure = app.prepareRecordedSwitch(ctx, root, inv, bindings, choice, request, name, stderr)
	}
	if failure != nil {
		return fail(failure)
	}
	var moving *replacedAgent
	if !elsewhere {
		// move_session.rs:131-140 (run.rs:425): a same-pane switch refuses
		// while the old runtime may live (check_process), whichever session
		// it recorded.
		if failure := preflightResume(ctx, bindings.process, *choice); failure != nil {
			return lost(failure)
		}
	} else {
		// run.rs:416-450: from another pane the switch is a move that first
		// asks the old agent, once, to save its notes.
		remembered, failure := readResumeSnapshot(ctx, store, identitySelection{explicit: new(string(choice.Identity.ID))}, false)
		if failure != nil {
			return fail(failure)
		}
		handoff := func(old core.Binding) *output.Failure {
			return app.requestHandoff(ctx, root, store, choice.Identity, old, nil)
		}
		if moving, failure = app.moveBinding(ctx, bindings, store, target, *remembered, &effect, handoff); failure != nil {
			return lost(failure)
		}
	}
	// The binding may have gone since the first look, and its agent run on.
	if continues {
		if failure := bindings.unboundSessionRunning(ctx, *choice, switchRetry(request, name)); failure != nil {
			return fail(failure)
		}
	}
	// run.rs:452-458: a switch that moved is bound here; a same-pane switch
	// found the old agent ended.
	effect = effectOldEnded
	if moving != nil {
		effect = effectBoundHere
	}
	plan.binding.moving = moving
	bound := func(binding *core.Binding) { checked, effect = binding, effectBoundHere }
	plan.launchFailure = func(failure *output.Failure, spawned bool) *output.Failure {
		if !spawned {
			if other := bindings.startedInstead(ctx, choice.Identity.ID, checked); other != nil {
				return other
			}
		}
		return wrap(failure, switchLaunchEffect(spawned))
	}
	return app.launchSwitch(ctx, root, store, target, choice, driver, request, plan, firstStart, closeStore, lost, bound, stdout, stderr)
}

// prepareRecordedSwitch is select_command on D's remembered record
// (resume.rs:280-330) through check_process: the resume plan, the no-preset warning (run.rs:318), the channel refusal (run.rs:413)
// and move_session.rs:131-140.
func (app application) prepareRecordedSwitch(ctx context.Context, root home.Root, inv invocation, bindings bindingCLI,
	choice *core.ResumeSnapshot, request switchRequest, name string, stderr io.Writer,
) (runPlan, *output.Failure) {
	selected, failure := resolveResumePlan(root, choice, requestedChannelMode(inv))
	if failure != nil {
		return runPlan{}, failure
	}
	// run.rs:400-413: the channel preflight runs before the move; its failure
	// keeps resumeChannelFailure's remedy, and only a channel that would be
	// used is refused, since a handoff cannot travel through it.
	options, failure := app.checkResumeOptions(ctx, root, bindings.store, inv, choice, choice.Selected.Driver, inBuiltIn(app), stderr)
	if failure != nil {
		return runPlan{}, failure
	}
	plan, failure := prepareExactResume(ctx, root, inv, choice, selected, stderr, app.providers, options)
	if failure != nil {
		return runPlan{}, failure
	}
	if selected.Channel != nil && *selected.Channel {
		return runPlan{}, switchChannelRefusal(request, &name)
	}
	if app.launch == nil {
		return runPlan{}, switchLaunchUnavailable()
	}
	return plan, nil
}

// prepareSwitchRelaunch is select_command for a driver with no remembered
// record (resume.rs:261-271): registry.relaunch(D) is D's bare registered
// executable, resumed nothing, so no preset warning follows. D then applies
// --model/--effort (run.rs:338-350), a channel stays off unless requested
// (no channel is enabled by default; a requested one is preflighted, then
// refused at run.rs:413), and the same check_process guards the old runtime.
func (app application) prepareSwitchRelaunch(ctx context.Context, root home.Root, inv invocation, bindings bindingCLI,
	choice *core.ResumeSnapshot, request switchRequest, name string, stderr io.Writer,
) (runPlan, *output.Failure) {
	fresh := invocation{path: inv.path, options: map[string]string{}, operands: []string{string(choice.Identity.Name), name}}
	// A fresh launch keeps the requested channel mode (resume_mode with
	// resuming false): --channel preflights through prepareRun, whose failure
	// is native channel_preflight_failure unchanged.
	for _, option := range []string{"model", "effort", "host", "channel"} {
		if value, ok := inv.options[option]; ok {
			fresh.options[option] = value
		}
	}
	// A seat that runs in a profile stays in it with its next driver.
	if profile := choice.Profile(); profile != "" {
		fresh.options["profile"] = profile
	}
	options, words, failure := app.checkFreshOptions(ctx, root, bindings.store, inv, choice, core.DriverName(name), stderr)
	if failure != nil {
		return runPlan{}, failure
	}
	fresh.operands = append(fresh.operands, words...)
	plan, failure := prepareRun(ctx, root, fresh, runCallerHosts{}, app.providers)
	if failure != nil {
		return runPlan{}, failure
	}
	plan.options = options
	plan.binding = bindingSelection{id: choice.Identity.ID}
	if requestedChannelMode(inv) == channelRequired {
		return runPlan{}, switchChannelRefusal(request, &name)
	}
	if app.launch == nil {
		return runPlan{}, switchLaunchUnavailable()
	}
	return plan, nil
}

func switchLaunchUnavailable() *output.Failure {
	return bindingFailure("RUN_LAUNCH_FAILED", "Could not prepare the foreground launch. No agent was launched.", 1)
}

// launchSwitch is run.rs:463-589 for a same-pane switch whose old agent
// ended: the handoff context as D's initial message, the bind, then
// switch_driver::activate before the launch.
func (app application) launchSwitch(ctx context.Context, root home.Root, store ports.Store,
	target moveTarget, choice *core.ResumeSnapshot, driver core.DriverName, request switchRequest, plan runPlan, firstStart bool, closeStore func() error,
	fail func(*output.Failure) int, bound func(*core.Binding), stdout, stderr io.Writer,
) int {
	if choice.Selected != nil && plan.resume != nil {
		replay, sessionModel := choice.ReplayPreset, choice.ResumeModel
		plan.rebound = func(binding core.BindingID, owner core.ProcessIncarnation) *ports.LaunchPresetCapture {
			if replay == nil && plan.profile == "" {
				return nil
			}
			if replay == nil {
				replay = &core.ResumeLaunchPreset{Executable: string(driver), Profile: plan.profile}
			}
			return reboundPreset(*replay, binding, owner, sessionModel, request.model, request.effort, app.caller.lookup)
		}
	}
	// The selection is a projection until activation, so the bind carries the
	// identity alone and activation proves the binding and record unchanged.
	bind := func(plan runPlan) (bindingEntry, *output.Failure) {
		unresumed := plan.binding
		unresumed.resume = nil
		// run.rs:518-523: a same-pane switch binds through
		// bind_existing_identity, whose reconcile_before_bind first reconciles
		// the identity's recorded binding (a pane whose marker now names
		// someone else is detached). Go's resume binds do that through
		// freshResume. A switch that moved was bound by move_binding and
		// never reconciles again.
		if unresumed.moving == nil {
			var failure *output.Failure
			if unresumed.freshResume, failure = readFreshResume(ctx, store, choice.Identity.ID); failure != nil {
				return bindingEntry{}, failure
			}
		}
		return target.bind(ctx, unresumed)
	}
	activate := func(entry bindingEntry, plan *runPlan) *output.Failure {
		// run.rs:497: a switch is a move, so once bound its refusals say so.
		bound(entry.binding)
		var activated *core.ResumeSnapshot
		err := store.Write(ctx, func(tx ports.StoreTx) error {
			var err error
			activated, err = tx.Bindings().ActivateResumeDriver(*choice, *entry.binding, driver)
			return err
		})
		if err != nil || activated == nil || (choice.Selected == nil) != (activated.Selected == nil) ||
			(choice.Selected != nil && activated.Selected.ProviderSession != choice.Selected.ProviderSession) {
			return bindingFailure("IDENTITY_CONFLICT",
				"The binding or selected driver's resume record changed before launch; no new agent was launched.", 5)
		}
		if plan.resume != nil {
			plan.resume.Fence = activated.Fence
			plan.binding.resume = activated
		}
		return nil
	}
	if firstStart {
		return app.launchPreparedSwitch(ctx, root, store, choice.Identity, plan, closeStore, fail, bind, activate, stdout, stderr)
	}
	return app.launchHandoff(ctx, root, store, choice.Identity, driver, plan, closeStore, fail, bind, activate, stdout, stderr)
}

// launchHandoff is run.rs:463-489 shared by a switch and a fresh start
// (handing_off): the handoff context replaces the driver's initial message,
// the old session's preset is retained under its driver's key, then the
// caller's bind, its activation (a switch only) and the launch.
func (app application) launchHandoff(ctx context.Context, root home.Root, store ports.Store, identity core.Identity,
	driver core.DriverName, plan runPlan, closeStore func() error, fail func(*output.Failure) int,
	bind func(runPlan) (bindingEntry, *output.Failure), activate func(bindingEntry, *runPlan) *output.Failure,
	stdout, stderr io.Writer,
) int {
	if app.requests == nil {
		opened, ok := store.(*storage.Storage)
		if !ok {
			return fail(resumeStoreFailure())
		}
		app.requests = storage.NewRequestService(opened, wallClock{})
	}
	handoff, failure := app.handoffContext(ctx, root, identity, uint64(wallClock{}.NowMs()))
	if failure != nil {
		return fail(failure)
	}
	args, ok := initialHandoffMessage(driver, plan.command.Args, handoff)
	if !ok {
		return fail(bindingFailure("RESUME_UNSUPPORTED", "The driver refused the handoff; no new agent was launched.", 1))
	}
	plan.command.Args = args
	return app.launchPreparedSwitch(ctx, root, store, identity, plan, closeStore, fail, bind, activate, stdout, stderr)
}

func (app application) launchPreparedSwitch(ctx context.Context, root home.Root, store ports.Store, identity core.Identity,
	plan runPlan, closeStore func() error, fail func(*output.Failure) int,
	bind func(runPlan) (bindingEntry, *output.Failure), activate func(bindingEntry, *runPlan) *output.Failure,
	stdout, stderr io.Writer,
) int {
	plan.closeStore = closeStore
	// run.rs:473-484: the old session's preset stays under its driver's key.
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		return tx.Bindings().RetainLaunchPreset(identity.ID)
	}); err != nil {
		return fail(resumeOutputFailure(err))
	}
	entry, failure := bind(plan)
	if failure != nil {
		return fail(resumeOutputFailure(failure))
	}
	if entry.binding == nil {
		return fail(resumeConflict())
	}
	if activate != nil {
		if failure := activate(entry, &plan); failure != nil {
			return fail(failure)
		}
	}
	return app.launch(ctx, root, store, entry, plan, stdout, stderr)
}

// resumeDriverFailure maps a storage refusal (an unsupported driver) to its
// own text and any other error like an ordinary resume.
func resumeDriverFailure(err error) *output.Failure {
	var failure *core.RequestFailure
	if errors.As(err, &failure) {
		return &output.Failure{Code: failure.Code, Message: failure.Message, Status: failure.Status, Reason: failure.Reason}
	}
	return resumeOutputFailure(err)
}

// switchLaunchEffect is the effect of a switch refused inside its launch: it
// is bound here (run.rs:497) until the spawn, then Launched (run.rs:800).
func switchLaunchEffect(spawned bool) launchEffect {
	if spawned {
		return effectLaunched
	}
	return effectBoundHere
}
