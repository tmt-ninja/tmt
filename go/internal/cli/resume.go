package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/agy"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/profile"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/providerconfig"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func (app application) runResume(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) int {
	// Native resume_command.rs prepare (:85-87): an unnamed resume, show or
	// forget refuses a shared runtime host before anything else.
	if len(inv.operands) == 0 {
		if failure := requireIndependentHost(ctx, ""); failure != nil {
			return publish(stdout, stderr, failure, false)
		}
	}
	// Native dispatches --forget only with an explicit name. The nameless
	// form follows ordinary caller selection and exact resume.
	switch {
	case inv.has("show"):
		return publish(stdout, stderr, app.runResumeInspect(ctx, root, inv), false)
	case inv.has("forget-launch"), inv.has("forget") && len(inv.operands) > 0:
		return publish(stdout, stderr, app.runResumeForget(ctx, root, inv), false)
	}
	fail := func(report *output.Failure) int { return app.refuseLaunch(stdout, stderr, report) }
	// Native run_observed loads the settings and requires channel opt-in
	// before providers.toml and the launch host.
	if failure := requireLaunchSettings(root, inv); failure != nil {
		return fail(failure)
	}
	providers, failure := readLaunchProviders(root)
	if failure != nil {
		return fail(failure)
	}
	app.providers = providers
	if len(inv.operands) == 0 {
		// In a built-in terminal, no name is the member it belongs to.
		if here, _ := app.implicitMember(ctx, root, inv.options["host"]); here != nil && here.Marker != nil {
			inv.operands = []string{string(here.Marker.IdentityID)}
		}
	}
	if failure := app.resumeHeadless(ctx, root, &inv); failure != nil {
		return fail(failure)
	}
	member, failure := app.launchMember(ctx, root, inv.options["host"], strings.Join(inv.operands, ""))
	if failure != nil {
		return fail(failure)
	}
	builtin := inv.options["host"] == "pty" || member != nil
	if builtin {
		if len(inv.operands) == 0 {
			return fail(bindingFailure("IDENTITY_REQUIRED", "Specify the saved identity to resume in a built-in member.", 1))
		}
		if member == nil {
			if status, handled := app.resumeSuspended(ctx, root, inv, stdout, stderr); handled {
				return status
			}
			return app.startPTYLaunch(ctx, root, inv, true, inv.operands[0], stdout, stderr)
		}
	}
	// Native run_observed: Host::for_caller elects the caller's external pane
	// for its own --host or no host; any other explicit host is refused
	// before any state is read.
	var external *host.ExternalFocusCaller
	if selected := inv.options["host"]; !builtin {
		if external, failure = app.launchCaller(ctx, root); failure != nil {
			return fail(failure)
		}
		if selected == "tmux" && (external != nil || app.callerOutsideAnyHost(root)) ||
			selected != "" && selected != "tmux" && (external == nil || external.Server.Host != selected) {
			return fail(externalHostRefused(selected))
		}
	}
	for _, option := range []string{"model", "effort"} {
		if inv.has(option) && !validResumeSetting(inv.options[option]) {
			return fail(bindingFailure("RESUME_SETTINGS_INVALID", "Model and effort must be bounded, non-option tokens.", 1))
		}
	}
	if status, handled := app.resumeSuspended(ctx, root, inv, stdout, stderr); handled {
		return status
	}
	// Native resume_command.rs execute: a named resume goes straight to
	// run_observed, which starts the built-in host for a caller in no host
	// with no --host (run_command.rs:270-279). Only the executable itself
	// may start the built-in host (processEntry).
	// From inside any host, a member that ended in its built-in terminal is
	// started again there too: that terminal is still its own.
	if !builtin && inv.options["host"] == "" && len(inv.operands) > 0 && app.processEntry &&
		(external == nil && app.callerOutsideAnyHost(root) ||
			!inv.has("move") && !inv.has("driver") && app.endedInBuiltIn(ctx, root, inv.operands[0])) {
		return app.startPTYLaunch(ctx, root, inv, true, inv.operands[0], stdout, stderr)
	}
	if member == nil {
		own, failure := app.anotherMembersTerminal(ctx, root, inv, true)
		if failure != nil {
			return fail(failure)
		}
		if own {
			return app.startPTYLaunch(ctx, root, inv, true, inv.operands[0], stdout, stderr)
		}
	}

	bindings := newBindingCLI(app.store, app.caller.lookup).forStart()
	bindings.root, bindings.stderr = root, stderr
	var selection identitySelection
	if external != nil {
		// Native resume_command.rs prepare: no name selects the identity
		// bound to the caller's pane, then resumes it by name.
		selection.explicit, failure = app.resumeOperandOrExternalCaller(ctx, root, inv, external)
	} else {
		selection, failure = app.selectResumeIdentity(ctx, inv)
	}
	if failure != nil {
		return fail(failure)
	}
	var claim callerClaim
	if member == nil && external == nil && (selection.explicit != nil || selection.claim != (callerClaim{})) {
		claim, failure = bindings.callerClaim(ctx)
		if failure != nil {
			return fail(bindings.slowStart(launchCallerUnverified()))
		}
	}
	if selection.explicit == nil && selection.claim != claim {
		return fail(resumeConflict())
	}

	after := ctx
	selector := ""
	if selection.explicit != nil {
		selector = *selection.explicit
	}
	ctx, started := waitForStore(ctx, root, selector)
	defer started()
	unwaited := fail
	fail = func(failure *output.Failure) int { return unwaited(calledOff(ctx, failure)) }
	store := app.store
	var closeStore func() error
	if store == nil {
		opened, err := storage.Open(ctx, root)
		if err != nil {
			return fail(storeOpenFailure(err, resumeStoreFailure()))
		}
		closeStore = sync.OnceValue(opened.Close)
		store = opened
	}
	defer app.finishObservedRun(after, root, member == nil && external == nil, closeStore, stderr, "could not close remembered session state")
	bindings.store = store
	// The caller's pane a resume binds: its tmux pane, read through the
	// bindings as they are when the bind runs, or its external pane.
	destination := resumeDestination{
		verified: func(ctx context.Context) bool { return bindings.tmuxDestinationVerified(ctx, claim) },
		bind: func(ctx context.Context, selected bindingSelection) (bindingEntry, *output.Failure) {
			return bindings.bind(ctx, claim.pane, claim, selected)
		},
	}
	if external != nil {
		destination = app.externalResumeDestination(root, bindings, external)
	}
	// Native parser.rs: --driver always moves (move_running), so --move
	// with --driver is the switch; in a built-in member the member is the
	// destination (run_command/pty.rs re-entry, then move_session).
	target := bindings.tmuxMoveTarget(claim)
	switch {
	case member != nil:
		target = bindings.memberMoveTarget(root, *member)
	case external != nil:
		target = bindings.externalMoveTarget(root, external)
	}
	if inv.has("driver") {
		return app.runResumeSwitch(ctx, root, inv, bindings, store, selection, target, closeStore, stdout, stderr)
	}
	boundHere, failure := app.memberBoundAt(ctx, store, selection, target)
	if failure != nil {
		return fail(failure)
	}
	// A member that is already bound to this pane has nothing to move.
	if inv.has("move") && !boundHere {
		return app.runResumeMove(ctx, root, inv, bindings, store, selection, target, nil, closeStore, stdout, stderr)
	}
	if builtin && inv.has("new") {
		return app.runFreshPTYResume(ctx, root, inv, bindings, selection, *member, closeStore, stdout, stderr)
	}
	if inv.has("new") {
		return app.runResumeFresh(ctx, root, inv, bindings, store, selection, destination, closeStore, stdout, stderr)
	}
	verified := func() bool { return destination.verified(ctx) }
	if member != nil {
		verified = func() bool {
			fresh, err := pty.ObserveMemberCaller(ctx, root, member.PaneID, member.Socket, os.Getpid())
			return err == nil && fresh != nil && fresh.Supervisor == member.Supervisor && fresh.Program == member.Program
		}
	}
	bind := func(plan runPlan) (bindingEntry, *output.Failure) {
		if member != nil {
			return bindings.bindPTY(ctx, root, *member, plan.binding)
		}
		return bindings.bindExactResume(ctx, destination, plan)
	}
	// The recorded agent has ended, but its old pane is open and still the
	// member's. Moving here is the missing step. When the old pane's host does
	// not answer, the move refuses and names that host.
	endedElsewhere := func(snapshot core.ResumeSnapshot) bool {
		old := snapshot.PriorBinding
		if old == nil || boundHere {
			return false
		}
		state, _ := core.EvaluateBinding(snapshot.Identity, old, bindings.probePriorBinding(ctx, root, *old))
		return state == core.BindingActive || state == core.BindingUnknown
	}
	var plan runPlan
	var entry bindingEntry
	for attempt := 1; ; attempt++ {
		var move bool
		var checked *core.ResumeSnapshot
		plan, entry, checked, move, failure = app.bindResume(ctx, root, inv, bindings, selection, verified, endedElsewhere, bind, stderr)
		if failure == nil && !move {
			break
		}
		if checked == nil {
			if _, other := bindings.startedElsewhere(ctx, selection); other != nil {
				return fail(other)
			}
		} else if other := bindings.startedInstead(ctx, checked.Identity.ID, checked.PriorBinding); other != nil {
			return fail(other)
		}
		if move {
			return app.runResumeMove(ctx, root, inv, bindings, store, selection, target, checked, closeStore, stdout, stderr)
		}
		if attempt == resumeAttempts || failure.Message != storage.ResumeChanged {
			return fail(bindings.slowStart(failure))
		}
	}
	plan.closeStore = closeStore
	plan.launchFailure = func(failure *output.Failure, spawned bool) *output.Failure {
		if !spawned {
			// Another resume may have taken the member to its pane since the bind.
			if other := bindings.startedInstead(ctx, entry.identity.ID, entry.binding); other != nil {
				return other
			}
		}
		return failure
	}
	return app.launch(ctx, root, store, entry, plan, stdout, stderr)
}

// bindResume checks the member once, prepares its launch and binds it. move
// reports a member that has to be moved here instead; nothing was bound then.
// checked are the rows that were found ended, when it came that far.
func (app application) bindResume(ctx context.Context, root home.Root, inv invocation, bindings bindingCLI, selection identitySelection,
	verified func() bool, endedElsewhere func(core.ResumeSnapshot) bool, bind func(runPlan) (bindingEntry, *output.Failure), stderr io.Writer,
) (_ runPlan, _ bindingEntry, checked *core.ResumeSnapshot, move bool, _ *output.Failure) {
	refuse := func(failure *output.Failure) (runPlan, bindingEntry, *core.ResumeSnapshot, bool, *output.Failure) {
		return runPlan{}, bindingEntry{}, checked, false, failure
	}
	snapshot, failure := bindings.reconcileResumeAfterDestinationCheck(ctx, selection, stderr, verified)
	if failure != nil {
		return refuse(failure)
	}
	checked = snapshot
	probe := app.caller.lookup
	if snapshot.Selected != nil {
		// Native resume.rs probes the provider tree the exact launch would use.
		probe = providerProbeLookup(probe, resumeProbeEntries(root, snapshot, app.providers, probe))
	}
	if failure := resumeSessionPresenceFailure(ctx, snapshot, inv.has("retry"), probe); failure != nil {
		return refuse(failure)
	}
	if endedElsewhere(*snapshot) {
		return runPlan{}, bindingEntry{}, checked, true, nil
	}
	selected, failure := resolveResumePlan(root, snapshot, requestedChannelMode(inv))
	if failure != nil {
		return refuse(failure)
	}
	if err := bindings.store.Read(ctx, func(tx ports.StoreTx) error {
		return verifyBindingResume(tx, snapshot)
	}); err != nil {
		return refuse(resumeOutputFailure(err))
	}
	if app.launch == nil {
		return refuse(bindingFailure("RUN_LAUNCH_FAILED", "Could not prepare the foreground launch. No agent was launched.", 1))
	}
	options, failure := app.checkResumeOptions(ctx, root, bindings.store, inv, snapshot, snapshot.Selected.Driver, inBuiltIn(app), stderr)
	if failure != nil {
		return refuse(failure)
	}
	plan, failure := prepareExactResume(ctx, root, inv, snapshot, selected, stderr, app.providers, options)
	if failure != nil {
		return refuse(failure)
	}
	entry, failure := bind(plan)
	if failure != nil {
		return refuse(resumeOutputFailure(failure))
	}
	return plan, entry, checked, false, nil
}

// memberBoundAt reports whether the member's binding is the destination pane.
func (app application) memberBoundAt(ctx context.Context, store ports.Store, selection identitySelection, target moveTarget) (bool, *output.Failure) {
	snapshot, failure := readResumeSnapshot(ctx, store, selection, true)
	if failure != nil || snapshot == nil || snapshot.PriorBinding == nil {
		return false, failure
	}
	old := snapshot.PriorBinding
	return old.Server.Socket == target.socket && old.PaneID == target.pane, nil
}

func (b bindingCLI) bindExactResume(ctx context.Context, destination resumeDestination, plan runPlan) (bindingEntry, *output.Failure) {
	if plan.binding.resume == nil || plan.resume == nil || !sameResumePlan(plan.binding.resumePlan, plan.resume.ResumePlan) {
		return bindingEntry{}, resumeConflict()
	}
	return destination.bind(ctx, plan.binding)
}

// resumeDestination is the caller's pane a resume reconciles against and
// binds: verified rechecks it before any reconciliation writes; bind is
// that host's bind.
type resumeDestination struct {
	verified func(context.Context) bool
	bind     func(context.Context, bindingSelection) (bindingEntry, *output.Failure)
}

// resumeOperandOrExternalCaller is the resume name in an external pane:
// the operand, else the identity bound to the caller's pane (nil when it
// is unbound, which resolveResumeIdentity refuses like the tmux caller).
func (app application) resumeOperandOrExternalCaller(ctx context.Context, root home.Root, inv invocation,
	caller *host.ExternalFocusCaller,
) (*string, *output.Failure) {
	if len(inv.operands) > 0 {
		return &inv.operands[0], nil
	}
	return externalCallerIdentity(ctx, root, caller)
}

func sameResumePlan(a, b core.ResumePlan) bool {
	return (a.Channel == nil) == (b.Channel == nil) && (a.Channel == nil || *a.Channel == *b.Channel)
}

// resolveResumePlan is native run.rs channel selection for an exact resume:
// require_enabled for an explicit --channel, then resume_mode over the choice
// remembered for the preferred driver; without experimental.channel the
// launch is plain. Channel records whether this resume requires a channel and
// fences it against drift.
func resolveResumePlan(root home.Root, snapshot *core.ResumeSnapshot, requested channelMode) (core.ResumePlan, *output.Failure) {
	var plan core.ResumePlan
	session := snapshot.Selected
	if session == nil || session.Driver != core.DriverClaude && session.Driver != core.DriverCodex && session.Driver != "pi" {
		return plan, nil
	}
	settings, err := loadSettings(root)
	if err != nil {
		return core.ResumePlan{}, talkConfigFailure()
	}
	enabled := settings["experimental.channel"].value == true
	if requested == channelRequired && !enabled {
		return core.ResumePlan{}, bindingFailure("CHANNEL_DISABLED", "Message channels require experimental.channel=true.", 1)
	}
	var remembered *bool
	if snapshot.PreferredDriver != nil && *snapshot.PreferredDriver == session.Driver {
		remembered = session.Channel
	}
	required := enabled && resumeChannelMode(requested, true, remembered) == channelRequired
	plan.Channel = &required
	return plan, nil
}

// resumeChannelFailure is native run.rs channel_preflight_failure: only an
// inherited (flagless) required channel suggests resuming without it. A
// driver switch hands off instead, so it suggests the same switch without the
// channel (run.rs:403-406, switch_driver::channel_retry).
func resumeChannelFailure(inv invocation, name core.Name, failure *output.Failure) *output.Failure {
	if requestedChannelMode(inv) != channelDefault {
		return failure
	}
	if driver, switching := inv.options["driver"]; switching {
		request := switchRequestFrom(inv)
		request.name = string(name)
		failure.Suggestion = switchChannelRetry(request, &driver)
		return failure
	}
	return inheritedResumeChannelFailure(name, failure)
}

// resumeChannelChoice is native run.rs remember_channel for a resume: only an
// explicit flag records the enrolled choice.
func resumeChannelChoice(inv invocation, required bool) *bool {
	if !rememberResumeChannel(requestedChannelMode(inv), true) {
		return nil
	}
	return &required
}

func (app application) runResumeInspect(ctx context.Context, root home.Root, inv invocation) output.Report {
	selection, failure := app.selectResumeIdentity(ctx, inv)
	if failure != nil {
		return failure
	}
	return withIdentityStore(ctx, root, app.store, resumeStoreFailure(), func(store ports.Store) output.Report {
		snapshot, failure := readResumeSnapshot(ctx, store, selection, false)
		if failure != nil {
			return failure
		}
		report := resumeInspectReport{snapshot: *snapshot}
		if err := store.Read(ctx, func(tx ports.StoreTx) error {
			for _, driver := range []core.DriverName{core.DriverAgy, core.DriverClaude, core.DriverCodex, "pi"} {
				record, err := tx.Bindings().ReadStartOptions(snapshot.Identity.ID, driver)
				if err != nil {
					return err
				}
				if options := record.Options; options != nil {
					report.options = append(report.options, resumeInspectOptions{driver, options.Kept, options.Names, options.Unknown})
				}
				choice, err := tx.Bindings().ReadResumeDriver(snapshot.Identity.ID, driver)
				if err != nil {
					return err
				}
				if choice != nil && choice.Selected != nil {
					report.remembered = append(report.remembered, driver)
				}
			}
			return nil
		}); err != nil {
			return resumeStoreFailure()
		}
		return report
	})
}

func (app application) runResumeForget(ctx context.Context, root home.Root, inv invocation) output.Report {
	selection, failure := app.selectResumeIdentity(ctx, inv)
	if failure != nil {
		return failure
	}
	preset := inv.has("forget-launch")
	return withIdentityStoreError(ctx, root, app.store, func(err error) *output.Failure {
		if !preset && errors.Is(err, os.ErrPermission) {
			return identityStorageNotWritable(root, "No remembered session was changed.")
		}
		return resumeStoreFailure()
	}, func(store ports.Store) output.Report {
		var report resumeForgetReport
		err := store.Write(ctx, func(tx ports.StoreTx) error {
			identity, err := resolveResumeIdentity(tx, selection)
			if err != nil {
				return err
			}
			if preset {
				report.message = fmt.Sprintf("Forgot %s's launch preset.", identity.Name)
				return tx.Bindings().ForgetResumeLaunch(*identity)
			}
			driver, err := tx.Bindings().ForgetResume(*identity)
			if err != nil {
				return err
			}
			if driver == nil {
				report.message = fmt.Sprintf("%s has no remembered session.", identity.Name)
			} else {
				report.message = fmt.Sprintf("Forgot %s's remembered %s session.", identity.Name, *driver)
				report.forgotSession = true
			}
			return nil
		})
		switch {
		case preset && errors.Is(err, core.ErrIdentityInactive):
			return bindingFailure("NAME_NOT_FOUND", "The identity changed before clearing its launch preset.", 3)
		case selection.explicit != nil && errors.Is(err, core.ErrIdentityInactive):
			return identityMissing(*selection.explicit)
		case err != nil:
			return resumeOutputFailure(err)
		default:
			return report
		}
	})
}

type resumeForgetReport struct {
	message       string
	forgotSession bool
}

func (r resumeForgetReport) JSON() any                { return r.message }
func (resumeForgetReport) HumanStream() output.Stream { return output.Stdout }
func (resumeForgetReport) ExitStatus() int            { return 0 }
func (r resumeForgetReport) Human(w io.Writer) error {
	if r.forgotSession {
		return success(w, r.message)
	}
	_, err := fmt.Fprintln(w, r.message)
	return err
}

func (app application) selectResumeIdentity(ctx context.Context, inv invocation) (identitySelection, *output.Failure) {
	if len(inv.operands) > 0 {
		return identitySelection{explicit: &inv.operands[0]}, nil
	}
	selection, failure := app.caller.selectIdentity(ctx, inv)
	if failure != nil && failure.Code == "IDENTITY_REQUIRED" {
		app.hintMissingCallerPane(failure)
		return identitySelection{}, nil
	}
	return selection, failure
}

func resolveResumeIdentity(tx ports.StoreTx, selection identitySelection) (*core.Identity, error) {
	if selection.explicit == nil && selection.claim == (callerClaim{}) {
		return nil, unboundResumeCaller(tx)
	}
	identity, err := resolveSelectedIdentity(tx, selection)
	if failure, ok := err.(*output.Failure); ok && failure.Code == "IDENTITY_REQUIRED" {
		return nil, unboundResumeCaller(tx)
	}
	return identity, err
}

// Reconciliation is its own transaction. Its diagnostics and effects survive
// a later eligibility failure, and only the returned successor can launch.
func (b bindingCLI) reconcileResumeSnapshot(ctx context.Context, selection identitySelection, destination resumeDestination, stderr io.Writer) (*core.ResumeSnapshot, *output.Failure) {
	return b.reconcileResumeAfterDestinationCheck(ctx, selection, stderr, func() bool { return destination.verified(ctx) })
}

func (b bindingCLI) tmuxDestinationVerified(ctx context.Context, claim callerClaim) bool {
	if b.discover == nil {
		return false
	}
	caller, err := b.discover(ctx, claim.pane.Server, claim.serverPID, claim.pane.PaneID, os.Getpid())
	return err == nil && caller.Pane == claim.pane && caller.Server.PID == claim.serverPID &&
		(claim.process.PID == 0 || caller.Process == claim.process && claim.matchesServer(caller.Server))
}

func (b bindingCLI) reconcileResumeAfterDestinationCheck(ctx context.Context, selection identitySelection,
	stderr io.Writer, verified func() bool,
) (*core.ResumeSnapshot, *output.Failure) {
	snapshot, failure := b.readEndedResumeSnapshot(ctx, selection, stderr)
	if failure != nil {
		return nil, failure
	}
	// Never let a stale destination claim trigger global cleanup.
	if !verified() {
		return nil, callerPaneMissing()
	}

	var purged []core.PurgedResumeSession
	var successor *core.ResumeSnapshot
	err := b.store.Write(ctx, func(tx ports.StoreTx) error {
		var err error
		successor, purged, err = tx.Bindings().ReconcileResume(snapshot)
		return err
	})
	if err != nil {
		return nil, resumeOutputFailure(err)
	}
	for _, row := range purged {
		_ = warn(stderr, fmt.Sprintf("%s: forgot %s's remembered %s session; that driver is no longer registered.", flavor.Binary, row.Name, row.Driver))
	}
	if successor == nil {
		if snapshot != nil || selection.explicit == nil {
			return nil, resumeConflict()
		}
		name := *selection.explicit
		if near := b.nearName(ctx, name); near != "" {
			failure := bindingFailure("RESUME_UNAVAILABLE", fmt.Sprintf("No member is named %s. Nothing was started.", name), 1)
			failure.Reason = "no_remembered_session"
			failure.Suggestion = fmt.Sprintf("Did you mean %s? %s", near, resumeCommand(near))
			return nil, failure
		}
		failure := bindingFailure("RESUME_UNAVAILABLE",
			fmt.Sprintf("%s has no remembered session to resume. Start fresh with: "+flavor.Binary+" run %s", name, name), 1)
		failure.Reason = "no_remembered_session"
		return nil, failure
	}
	return successor, nil
}

func readResumeSnapshot(ctx context.Context, store ports.Store, selection identitySelection, allowTextMiss bool) (*core.ResumeSnapshot, *output.Failure) {
	var snapshot *core.ResumeSnapshot
	err := reconciled(store, selection).Read(ctx, func(tx ports.StoreTx) error {
		identity, err := resolveResumeIdentity(tx, selection)
		if err != nil {
			if failure, ok := err.(*output.Failure); allowTextMiss && selection.explicit != nil &&
				!core.IsCanonicalIdentityID(*selection.explicit) && ok && failure.Code == "NAME_NOT_FOUND" {
				return nil
			}
			return err
		}
		snapshot, err = tx.Bindings().ReadResume(identity.ID)
		if err != nil {
			return err
		}
		if snapshot == nil {
			return resumeConflict()
		}

		return nil
	})
	if err != nil {
		return nil, resumeOutputFailure(err)
	}
	return snapshot, nil
}

func unboundResumeCaller(tx ports.StoreTx) error {
	identities, err := tx.Identities().List()
	if err != nil {
		return err
	}
	var names []string
	for _, identity := range identities {
		if identity.Lifetime != core.LifetimeSaved {
			continue
		}
		metadata, err := tx.Identities().ReadMetadata(identity.ID)
		if err != nil {
			return err
		}
		if metadata[core.UserMark] != "true" {
			names = append(names, string(identity.Name))
		}
	}
	if len(names) == 0 {
		failure := bindingFailure("IDENTITY_REQUIRED", outsideMembers+", and no agent is saved.", 1)
		failure.Suggestion = startCommand("<name>", "claude")
		return failure
	}
	return bindingFailure("IDENTITY_REQUIRED", outsideMembers+". Add the name of one: "+strings.Join(names, ", "), 1)
}

func resumeConflict() *output.Failure {
	return bindingFailure("RUNTIME_CONFLICT", storage.ResumeChanged, 5)
}

func resumeStoreFailure() *output.Failure {
	return bindingFailure("IDENTITY_ERROR", "Could not access remembered session state.", 1)
}

func resumeOutputFailure(err error) *output.Failure {
	var failure *output.Failure
	if !errors.As(err, &failure) {
		var typed *core.RequestFailure
		if !errors.As(err, &typed) {
			return resumeStoreFailure()
		}
		failure = responseServiceFailure(typed)
	}
	// Storage emits native command hints. Keep the corresponding actions on
	// this executable while the Go home is isolated.
	report := *failure
	report.Message = strings.NewReplacer(
		"Start fresh with: tmt run ", "Start fresh with: "+flavor.Binary+" run ",
	).Replace(report.Message)
	return &report
}

// Admission follows spawn, so even a typed storage refusal must account for a
// foreground command that already started.
func resumeAdmissionFailure(err error) *output.Failure {
	var typed *core.RequestFailure
	switch {
	case errors.As(err, &typed) && typed != nil:
		report := resumeOutputFailure(typed)
		if report.Message == storage.ResumeChanged {
			report.Message = "Another command changed this member after the foreground command started. Inspect its pane before retrying."
		}
		return report
	case err == nil || errors.Is(err, errHookLaunchChanged):
		return bindingFailure("RUNTIME_CONFLICT", "Resume evidence changed after the foreground command started. Inspect its pane before retrying.", 5)
	default:
		return bindingFailure("RUN_LAUNCH_FAILED", "The foreground command started but its runtime could not be recorded. Inspect its pane before retrying.", 1)
	}
}

type resumeInspectReport struct {
	snapshot core.ResumeSnapshot
	// remembered are the agents this identity has a session with.
	remembered []core.DriverName
	options    []resumeInspectOptions
}

// resumeInspectOptions are the options of the member's last start with a tool.
// Only this command shows the kept words: they can hold private paths.
type resumeInspectOptions struct {
	Driver core.DriverName `json:"driver"`
	Kept   []string        `json:"kept,omitempty"`
	// Names are options whose values are not kept.
	Names   []string `json:"names,omitempty"`
	Unknown int      `json:"unknown,omitzero"`
}

type resumeInspectPreset struct {
	Profile    string            `json:"profile,omitzero"`
	Executable string            `json:"executable"`
	Model      *string           `json:"model"`
	Effort     *string           `json:"effort"`
	Env        map[string]string `json:"env"`
	Associated bool              `json:"associated"`
}

type resumeInspectDocument struct {
	Identity core.Name            `json:"identity"`
	Launch   *resumeInspectPreset `json:"launch"`
	// Remembered names every agent whose session a switch would continue.
	Remembered []core.DriverName `json:"remembered,omitempty"`
	// StartOptions has no entry for a tool whose options are not known.
	StartOptions []resumeInspectOptions `json:"startOptions,omitempty"`
}

func (r resumeInspectReport) JSON() any {
	doc := resumeInspectDocument{Identity: r.snapshot.Identity.Name, Remembered: r.remembered, StartOptions: r.options}
	if preset := r.snapshot.LaunchPreset; preset != nil {
		doc.Launch = &resumeInspectPreset{
			Executable: preset.Executable, Profile: preset.Profile, Model: preset.Model, Effort: preset.Effort,
			Env: preset.Env, Associated: preset.Associated,
		}
	}
	return doc
}

func (resumeInspectReport) HumanStream() output.Stream { return output.Stdout }
func (resumeInspectReport) ExitStatus() int            { return 0 }
func (r resumeInspectReport) Human(w io.Writer) error {
	return output.EncodeJSON(w, r.JSON(), "  ")
}

func preflightResume(ctx context.Context, observe func(context.Context, int) (runtime.Observation, error), snapshot core.ResumeSnapshot) *output.Failure {
	binding := snapshot.PriorBinding
	if binding == nil || binding.Session.Runtime == nil {
		return nil
	}
	pid := binding.Session.Runtime.PID
	var observed runtime.Observation
	// Native preflight_attached (run_command/resume.rs:26-64) observes the
	// recorded process on every host: the agent is a local process whether
	// its pane is tmux, the built-in host or an approved external host.
	if observe != nil && pid > 0 && pid <= math.MaxInt32 {
		expected := runtime.Incarnation{PID: int(pid), Start: binding.Session.Runtime.StartIdentity}
		var err error
		observed, err = observe(ctx, expected.PID)
		if err == nil && observed.Match(expected) == runtime.Gone {
			return nil
		}
	}
	name := snapshot.Identity.Name
	reason := fmt.Sprintf("TMT could not read process %d of %s, which may still run in pane %s.", pid, name, binding.PaneID)
	next := "Look at its pane with: " + flavor.Binary + " check -- " + core.CommandWord(string(name))
	why := ""
	switch observed.State {
	case runtime.Alive:
		why = agentAlive
		reason = fmt.Sprintf("%s's agent still runs in pane %s.", name, binding.PaneID)
	case runtime.Suspended:
		why = agentSuspended
		reason = fmt.Sprintf("%s's agent is suspended in pane %s.", name, binding.PaneID)
	}
	failure := bindingFailure("RUNTIME_CONFLICT", reason+" No new agent was launched. "+next, 5)
	failure.Reason = why
	return failure
}

// agentAlive and agentSuspended are preflightResume's reasons when the exact
// recorded agent runs, or a person suspended it with Ctrl-Z.
const (
	agentAlive     = "agent_alive"
	agentSuspended = "agent_suspended"
)

// alreadyRunning is resume's own answer for a member whose agent runs, here or
// on another host, so a caller that brings members back can skip it. Any other
// refusal is unchanged.
func (b bindingCLI) alreadyRunning(failure *output.Failure, snapshot core.ResumeSnapshot) *output.Failure {
	if failure == nil || failure.Reason != agentAlive && failure.Reason != agentSuspended {
		return failure
	}
	name, binding := snapshot.Identity.Name, *snapshot.PriorBinding
	reach := b.reachCommand(name, binding)
	if failure.Reason == agentSuspended && runtime.HoldsTerminal(binding.Session.Runtime.PID) {
		return bindingFailure("RUNTIME_CONFLICT", fmt.Sprintf(
			"%s's agent was stopped from outside its pane %s (%s), so fg does not help there. No new agent was launched. Restart it with the same conversation: %s",
			name, binding.PaneID, binding.Server.Host, flavor.Binary+" restart -- "+core.CommandWord(string(name))), 5)
	}
	if failure.Reason == agentSuspended {
		return bindingFailure("RUNTIME_CONFLICT", fmt.Sprintf(
			"%s's agent is suspended in pane %s (%s). No new agent was launched. Go to it, and type fg there: %s",
			name, binding.PaneID, binding.Server.Host, reach), 5)
	}
	return bindingFailure("ALREADY_RUNNING", fmt.Sprintf(
		"%s is already running in %s pane %s. No new agent was launched. Go to it with: %s",
		name, binding.Server.Host, binding.PaneID, reach), 5)
}

func resumeSessionPresenceFailure(ctx context.Context, snapshot *core.ResumeSnapshot, retry bool,
	lookup func(string) (string, bool),
) *output.Failure {
	session := snapshot.Selected
	if retry || session == nil {
		return nil
	}
	name, driver := snapshot.Identity.Name, session.Driver
	var failure *output.Failure
	switch selectedSessionPresence(ctx, snapshot, lookup) {
	case runtime.SessionMissing:
		where := ""
		if variable := runtime.SessionRootVariable(driver); variable != "" && snapshot.Profile() == "" {
			where = fmt.Sprintf(" If %s keeps it in another folder, set %s to that folder and resume again.", driver, variable)
		}
		failure = bindingFailure("RESUME_UNAVAILABLE", fmt.Sprintf(
			"%s was not started: %s no longer has its conversation %s.%s To start a new conversation from its notes instead, run: %s resume --new -- %s",
			name, driver, session.ProviderSession, where, flavor.Binary, core.CommandWord(string(name))), 1)
		failure.Reason = "session_missing"
	case runtime.SessionUnreadable:
		failure = bindingFailure("RESUME_UNAVAILABLE", fmt.Sprintf(
			"%s was not started: TMT may not read the file of its %s conversation %s. Check the file's owner and permissions, then run: %s",
			name, driver, session.ProviderSession, resumeCommand(name)), 1)
		failure.Reason = "session_unreadable"
	}
	return failure
}

// selectedSessionPresence is whether the provider still has the selected session.
func selectedSessionPresence(ctx context.Context, snapshot *core.ResumeSnapshot, lookup func(string) (string, bool)) runtime.SessionPresence {
	session := snapshot.Selected
	if preset := snapshot.ReplayPreset; preset != nil && filepath.Base(preset.Executable) != string(session.Driver) {
		// A wrapper can keep its transcript outside the provider's usual tree.
		return runtime.SessionUnknown
	}
	return runtime.ProbeSessionPresence(ctx, session.Driver, session.ProviderSession, lookup)
}

// prepareExactResume resumes the selected session. Native run.rs applies
// the session driver's providers.toml environment to a resumed child (never
// its command) and refuses a message channel when that changes the child.
func prepareExactResume(ctx context.Context, root home.Root, inv invocation, snapshot *core.ResumeSnapshot, selected core.ResumePlan,
	stderr io.Writer, providers providerconfig.Config, options *startOptionsPlan) (runPlan, *output.Failure) {
	plan, failure := exactResumePlan(ctx, root, inv, snapshot, selected, stderr, options)
	if failure != nil || snapshot.Selected == nil {
		return plan, failure
	}
	if request := switchRequestFrom(inv); inv.has("operation") && (request.model != nil || request.effort != nil) {
		plan.settings = &launchSettings{model: request.model, effort: request.effort}
	}
	if name := snapshot.Profile(); name != "" {
		plan, failure = applyProfile(ctx, root, plan, name)
		if failure == nil {
			_ = plan.profileReport.Human(stderr)
		}
		return plan, failure
	}
	plan.command.Env = profile.WithoutProfile(root, plan.command.Env)
	fileEnv := providers.ChildEnvironment(string(snapshot.Selected.Driver))
	if len(fileEnv) == 0 {
		return plan, nil
	}
	if (plan.claudeChannel || plan.piChannel || plan.codexChannel != nil) && providerEnvChangesChild(fileEnv, invoke.LookupEnv) {
		return runPlan{}, resumeChannelFailure(inv, snapshot.Identity.Name, providerEnvChannelRefused())
	}
	plan.command.Env = invoke.OverlayEnv(plan.command.Env, fileEnv)
	plan.fileSettings = true
	return plan, nil
}

func exactResumePlan(ctx context.Context, root home.Root, inv invocation, snapshot *core.ResumeSnapshot, selected core.ResumePlan, stderr io.Writer,
	options *startOptionsPlan,
) (runPlan, *output.Failure) {
	session := snapshot.Selected
	if session == nil || options == nil {
		return runPlan{}, resumeConflict()
	}
	dir, err := os.Getwd()
	if err != nil {
		return runPlan{}, bindingFailure("RUN_LAUNCH_FAILED", "Could not resolve the working directory. No agent was launched.", 1)
	}
	var executable string
	if preset := snapshot.ReplayPreset; preset != nil {
		executable = preset.Executable
		if strings.ContainsRune(executable, os.PathSeparator) && !filepath.IsAbs(executable) {
			// Resolve an explicit relative launcher from the requested working
			// directory, preserving traversal through symlink components.
			executable = dir + string(os.PathSeparator) + executable
		}
		executable, err = exec.LookPath(executable)
		if err != nil {
			return runPlan{}, bindingFailure("LAUNCH_FAILED", "Could not start the requested command.", 1)
		}
	}
	if options.folder.path != "" {
		dir = options.folder.path
	}
	if session.Driver == core.DriverAgy {
		if failure := (moveTarget{builtin: inv.options["host"] == "pty"}).builtinDriverRefusal(session.Driver); failure != nil {
			return runPlan{}, failure
		}
		model, effort := resumeSettings(inv, snapshot, "agy")
		if effort != "" {
			return runPlan{}, bindingFailure("RESUME_SETTINGS_INVALID", "The driver cannot replay the selected launch settings.", 1)
		}
		requested := requestedChannelMode(inv)
		var remembered *bool
		if snapshot.PreferredDriver != nil && *snapshot.PreferredDriver == session.Driver {
			remembered = session.Channel
		}
		if resumeChannelMode(requested, true, remembered) == channelRequired {
			settings, err := loadSettings(root)
			if err != nil {
				return runPlan{}, talkConfigFailure()
			}
			if settings["experimental.channel"].value == true {
				warnUnassociatedResume(stderr, snapshot)
				return runPlan{}, bindingFailure("CHANNEL_UNSUPPORTED", "This command has no message channel support.", 1)
			}
			if requested == channelRequired {
				return runPlan{}, bindingFailure("CHANNEL_DISABLED", "Message channels require experimental.channel=true.", 1)
			}
		}
		launch := ports.AgentLaunch{Identity: snapshot.Identity.ID, Name: snapshot.Identity.Name, Dir: dir, HomeDir: root.Dir}
		args, ok := options.give(dir, agy.WithLaunchModel([]string{"--conversation", session.ProviderSession}, model))
		if !ok {
			return runPlan{}, startOptionsUnavailable()
		}
		command, err := drivers.Command("agy", executable, launch, args)
		if err != nil {
			return runPlan{}, bindingFailure("RUNTIME_ERROR", "Could not prepare runtime resume.", 1)
		}
		if preset := snapshot.ReplayPreset; preset != nil {
			command.Env = resumeEnvironment(command.Env, preset.Env)
		}
		warnUnassociatedResume(stderr, snapshot)
		choice := resumeChannelChoice(inv, false)
		selected.Channel = choice
		return runPlan{binding: bindingSelection{id: snapshot.Identity.ID, resume: snapshot, resumePlan: selected},
			provider: "agy", command: command, channelChoice: choice, options: options,
			resume: &core.ResumeExpectation{IdentityID: snapshot.Identity.ID, Driver: session.Driver,
				ProviderSession: session.ProviderSession, Fence: snapshot.Fence, ResumePlan: selected}}, nil
	}
	if session.Driver == "pi" {
		return preparePiResume(ctx, root, inv, snapshot, selected, executable, dir, stderr, options)
	}
	var driver ports.Driver
	switch session.Driver {
	case core.DriverClaude:
		driver = claude.Driver{Executable: executable}
	case core.DriverCodex:
		driver = codex.Driver{Executable: executable}
	default:
		return runPlan{}, resumeConflict()
	}
	model, effort := resumeSettings(inv, snapshot, driver.Name())
	if session.Driver == core.DriverCodex {
		if options.next.Model != nil && !inv.has("model") {
			model = *options.next.Model
		}
		if options.next.Effort != nil && !inv.has("effort") {
			effort = *options.next.Effort
		}
	}
	launch := ports.AgentLaunch{
		Identity: snapshot.Identity.ID, Name: snapshot.Identity.Name, Dir: dir, HomeDir: root.Dir,
		Resume: session.ProviderSession, Model: model, Effort: effort,
	}
	plan := runPlan{
		binding: bindingSelection{id: snapshot.Identity.ID, resume: snapshot, resumePlan: selected}, provider: driver.Name(),
		options: options,
		resume: &core.ResumeExpectation{
			IdentityID: snapshot.Identity.ID, Driver: session.Driver, ProviderSession: session.ProviderSession,
			Fence: snapshot.Fence, ResumePlan: selected,
		},
	}
	warnUnassociatedResume(stderr, snapshot)
	required := selected.Channel != nil && *selected.Channel
	plan.channelChoice = resumeChannelChoice(inv, required)
	if required {
		if selectedDriver, ok := driver.(codex.Driver); ok {
			if selectedDriver.Executable == "" {
				selectedDriver.Executable, err = exec.LookPath(selectedDriver.Name())
				if err != nil {
					return runPlan{}, resumeChannelFailure(inv, snapshot.Identity.Name, channelLaunchFailure(err))
				}
			}
			qualified, failure := prepareCodexChannel(ctx, root, plan, selectedDriver, launch)
			if failure != nil {
				return runPlan{}, resumeChannelFailure(inv, snapshot.Identity.Name, failure)
			}
			return qualified, nil
		}
	}
	plan.command, err = driver.LaunchCommand(launch)
	if err != nil {
		return runPlan{}, bindingFailure("RUNTIME_ERROR", "Could not prepare runtime resume.", 1)
	}
	args, ok := options.give(dir, plan.command.Args)
	if !ok {
		return runPlan{}, startOptionsUnavailable()
	}
	plan.command.Args = args
	if preset := snapshot.ReplayPreset; preset != nil {
		plan.command.Env = resumeEnvironment(plan.command.Env, preset.Env)
	}
	if required {
		// The Claude channel composes onto the resumed command (native
		// ClaudeChannel preflight); Codex returned above.
		command, note, failure := preflightClaudeLaunch(ctx, root, plan.command)
		if failure != nil {
			return runPlan{}, resumeChannelFailure(inv, snapshot.Identity.Name, failure)
		}
		plan.command, plan.channelNote, plan.claudeChannel = command, note, true
	}
	return plan, nil
}

// warnUnassociatedResume is native run.rs:312-319: a resumed session with no
// replay preset launches the registered driver command, after its resume
// settings and before the channel preflight.
func warnUnassociatedResume(stderr io.Writer, snapshot *core.ResumeSnapshot) {
	if snapshot.ReplayPreset == nil {
		_ = warn(stderr, flavor.Binary+": no launch preset is associated with this session; using its registered driver command.")
	}
}

func inheritedResumeChannelFailure(name core.Name, failure *output.Failure) *output.Failure {
	failure.Suggestion = "This session was launched with a message channel; resume without it: " +
		flavor.Binary + " resume --no-channel -- " + core.CommandWord(string(name))
	return failure
}

func resumeSettings(inv invocation, snapshot *core.ResumeSnapshot, executable string) (model, effort string) {
	preset := snapshot.ReplayPreset
	if preset == nil && snapshot.ResumeModel == nil {
		// Native reuses only the model from an unassociated launch of the
		// same executable name, independent of its installation path.
		if launch := snapshot.LaunchPreset; launch != nil && !launch.Associated &&
			filepath.Base(launch.Executable) == filepath.Base(executable) && launch.Model != nil {
			model = *launch.Model
		}
	}
	if preset != nil {
		if preset.Model != nil {
			model = *preset.Model
		}
		if preset.Effort != nil {
			effort = *preset.Effort
		}
	}
	if snapshot.ResumeModel != nil {
		model = *snapshot.ResumeModel
	}
	if inv.has("model") {
		model = inv.options["model"]
	}
	if inv.has("effort") {
		effort = inv.options["effort"]
	}
	return model, effort
}

func resumeEnvironment(base []string, saved map[string]string) []string {
	var additions []string
	for key, value := range saved {
		if _, present := invoke.LookupEnv(key); !present {
			additions = append(additions, key+"="+value)
		}
	}
	slices.Sort(additions)
	return invoke.OverlayEnv(base, additions)
}

func validResumeSetting(value string) bool { return core.ValidTurnSetting(value) }
