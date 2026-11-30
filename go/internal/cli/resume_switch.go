package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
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
	store ports.Store, selection identitySelection, claim callerClaim, closeStore func() error, stdout, stderr io.Writer,
) int {
	name := inv.options["driver"]
	request := switchRequest{retry: inv.has("retry"), channel: requestedChannelMode(inv)}
	if len(inv.operands) > 0 {
		request.name = inv.operands[0]
	}
	for option, value := range map[string]**string{"model": &request.model, "effort": &request.effort} {
		if inv.has(option) {
			text := inv.options[option]
			*value = &text
		}
	}
	// run_command.rs launch_failure: every refusal of a switch says what
	// happened to the old agent and keeps its own remedy, else suggests
	// inspecting the panes and retrying the same switch.
	ended := false
	fail := func(report *output.Failure) int {
		report.Message += map[bool]string{false: " No new agent was launched.",
			true: " The old agent has ended. No new agent was launched."}[ended]
		if report.Suggestion == "" {
			report.Suggestion = "Inspect the old and caller panes before retrying: " + switchRetry(request, name)
		}
		return publish(stdout, stderr, report, false)
	}
	if !harnessName.MatchString(name) {
		return fail(bindingFailure("RESUME_UNSUPPORTED", "Invalid driver name; no new agent was launched.", 1))
	}
	driver := core.DriverName(name)
	var choice *core.ResumeSnapshot
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		identity, err := resolveResumeIdentity(tx, selection)
		if err != nil {
			return err
		}
		choice, err = tx.Bindings().ReadResumeDriver(identity.ID, driver)
		return err
	})
	if err != nil {
		return fail(resumeDriverFailure(err))
	}
	if choice == nil {
		return fail(resumeConflict())
	}
	if prior := choice.PriorBinding; prior != nil &&
		(prior.Server.Socket != claim.pane.Server || prior.PaneID != claim.pane.PaneID) {
		// Native move_binding rebinds a switch from another pane; that host
		// effect is CLI-01's (GO1-15 handoff).
		return fail(bindingUnavailable("resume --driver from another pane"))
	}
	if choice.Selected == nil {
		// Native select_command (resume.rs:261-271) relaunches D fresh through
		// registry.relaunch; an open GO1-15 step.
		return fail(bindingUnavailable("resume --driver without a remembered session for that driver"))
	}
	request.name = string(choice.Identity.Name)
	if choice.Selected.StaleAtMs != nil && !inv.has("retry") {
		// resume.rs:297-314: the stale switch target suggests retrying that record.
		failure := bindingFailure("RESUME_UNAVAILABLE", fmt.Sprintf(
			"%s's remembered %s session looked gone when it was last resumed. No new agent was launched.",
			choice.Identity.Name, choice.Selected.Driver), 1)
		failure.Suggestion, failure.Reason = switchStaleSuggestion(request, name), "session_stale"
		return fail(failure)
	}
	selected, failure := resolveResumePlan(root, choice, inv.has("retry"), requestedChannelMode(inv))
	if failure != nil {
		return fail(failure)
	}
	if choice.ReplayPreset == nil {
		// run.rs:318, before the channel and the move.
		_ = warn(stderr, flavor.Binary+": no launch preset is associated with this session; using its registered driver command.")
	}
	if selected.Channel != nil && *selected.Channel {
		// run.rs:413: a handoff launch cannot carry its input through a channel.
		return fail(switchChannelRefusal(request, &name))
	}
	// move_session.rs:131-140 (run.rs:425): a same-pane switch refuses while
	// the old runtime may live (check_process), whichever session it recorded.
	if failure := preflightResume(ctx, bindings.process, *choice); failure != nil {
		return fail(failure)
	}
	// run.rs: a same-pane switch found the old agent ended (OldEnded).
	ended = true
	if app.launch == nil {
		return fail(bindingFailure("RUN_LAUNCH_FAILED", "Could not prepare the foreground launch. No agent was launched.", 1))
	}
	plan, failure := prepareExactResume(ctx, root, inv, choice, selected)
	if failure != nil {
		return fail(failure)
	}
	if app.requests == nil {
		opened, ok := store.(*storage.Storage)
		if !ok {
			return fail(resumeStoreFailure())
		}
		app.requests = storage.NewRequestService(opened, wallClock{})
	}
	handoff, failure := app.handoffContext(ctx, root, choice.Identity, uint64(wallClock{}.NowMs()))
	if failure != nil {
		return fail(failure)
	}
	args, ok := initialHandoffMessage(choice.Selected.Driver, plan.command.Args, handoff)
	if !ok {
		return fail(bindingFailure("RESUME_UNSUPPORTED", "The driver refused the handoff; no new agent was launched.", 1))
	}
	plan.command.Args = args
	plan.closeStore = closeStore
	// The selection is a projection until activation, so the bind carries the
	// identity alone and activation proves the binding and record unchanged.
	unresumed := plan.binding
	unresumed.resume = nil
	entry, failure := bindings.bind(ctx, claim.pane, claim, unresumed)
	if failure != nil {
		return fail(resumeOutputFailure(failure))
	}
	if entry.binding == nil {
		return fail(resumeConflict())
	}
	var activated *core.ResumeSnapshot
	err = store.Write(ctx, func(tx ports.StoreTx) error {
		var err error
		activated, err = tx.Bindings().ActivateResumeDriver(*choice, *entry.binding, driver)
		return err
	})
	if err != nil || activated == nil || activated.Selected == nil ||
		activated.Selected.ProviderSession != choice.Selected.ProviderSession {
		return fail(bindingFailure("IDENTITY_CONFLICT",
			"The binding or selected driver's resume record changed before launch; no new agent was launched.", 5))
	}
	plan.resume.Fence = activated.Fence
	plan.binding.resume = activated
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
