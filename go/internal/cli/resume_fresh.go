package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// runResumeFresh is native run.rs for resume --new (resume.fresh) on the tmux
// host: the identity's remembered driver, else its preferred one, starts a
// fresh session in the caller's pane with the identity's notes and open
// request metadata as its first input. It never moves or stops the old agent:
// preflight_attached refuses while the remembered session's agent may live.
func (app application) runResumeFresh(ctx context.Context, root home.Root, inv invocation, bindings bindingCLI,
	store ports.Store, selection identitySelection, destination resumeDestination, closeStore func() error, stdout, stderr io.Writer,
) int {
	fail := func(report *output.Failure) int { return app.refuseLaunch(stdout, stderr, report) }
	snapshot, failure := bindings.reconcileResumeSnapshot(ctx, selection, destination, stderr)
	if failure = freshSnapshotFailure(snapshot, failure); failure != nil {
		return fail(failure)
	}
	plan, driver, failure := app.prepareFreshResume(ctx, root, bindings.store, inv, snapshot, stderr)
	if failure != nil {
		return fail(failure)
	}
	bind := func(plan runPlan) (bindingEntry, *output.Failure) {
		plan.binding.freshResume, failure = readFreshResume(ctx, store, snapshot.Identity.ID)
		if failure == nil {
			plan.binding.moving, failure = bindings.endedAgent(ctx, *plan.binding.freshResume)
		}
		if failure != nil {
			return bindingEntry{}, failure
		}
		entry, failure := destination.bind(ctx, plan.binding)
		if failure != nil {
			if other := bindings.startedInstead(ctx, snapshot.Identity.ID, plan.binding.freshResume.PriorBinding); other != nil {
				return entry, other
			}
			failure = bindings.unrecordedAgent(failure, *plan.binding.freshResume)
		}
		return entry, failure
	}
	return app.launchHandoff(ctx, root, store, snapshot.Identity, driver, plan, closeStore, fail, bind, nil, stdout, stderr)
}

// runFreshPTYResume is resume --new inside a built-in member: native pty.rs
// re-executes `resume --new` there, so it takes the same fresh path.
func (app application) runFreshPTYResume(ctx context.Context, root home.Root, inv invocation, bindings bindingCLI,
	selection identitySelection, member pty.MemberCallerEvidence, closeStore func() error, stdout, stderr io.Writer,
) int {
	fail := func(failure *output.Failure) int { return app.refuseLaunch(stdout, stderr, failure) }
	snapshot, failure := bindings.reconcileResumeAfterDestinationCheck(ctx, selection, stderr, func() bool {
		fresh, err := pty.ObserveMemberCaller(ctx, root, member.PaneID, member.Socket, os.Getpid())
		return err == nil && fresh != nil && fresh.Supervisor == member.Supervisor && fresh.Program == member.Program
	})
	if failure = freshSnapshotFailure(snapshot, failure); failure != nil {
		return fail(failure)
	}
	// The built-in host launches only the Claude and Codex drivers.
	if driver := freshDriver(snapshot); driver != nil && *driver != core.DriverClaude && *driver != core.DriverCodex {
		return fail(resumeConflict())
	}
	plan, driver, failure := app.prepareFreshResume(ctx, root, bindings.store, inv, snapshot, stderr)
	if failure != nil {
		return fail(failure)
	}
	bind := func(plan runPlan) (bindingEntry, *output.Failure) {
		plan.binding.freshResume, failure = readFreshResume(ctx, bindings.store, snapshot.Identity.ID)
		if failure == nil {
			plan.binding.moving, failure = bindings.endedAgent(ctx, *plan.binding.freshResume)
		}
		if failure != nil {
			return bindingEntry{}, failure
		}
		entry, failure := bindings.bindPTY(ctx, root, member, plan.binding)
		if failure != nil {
			if other := bindings.startedInstead(ctx, snapshot.Identity.ID, plan.binding.freshResume.PriorBinding); other != nil {
				return entry, other
			}
			failure = bindings.unrecordedAgent(failure, *plan.binding.freshResume)
		}
		return entry, failure
	}
	return app.launchHandoff(ctx, root, bindings.store, snapshot.Identity, driver, plan, closeStore, fail, bind, nil, stdout, stderr)
}

// freshSnapshotFailure is run.rs:150-156: a fresh start of an identity that
// does not exist launches nothing.
func freshSnapshotFailure(snapshot *core.ResumeSnapshot, failure *output.Failure) *output.Failure {
	// The resume reconcile reports a missing text name as having no
	// remembered session; for a fresh start it is the missing identity.
	missing := failure != nil && (failure.Code == "NAME_NOT_FOUND" || failure.Reason == "no_remembered_session")
	if failure != nil && !missing {
		return failure
	}
	if failure != nil || snapshot == nil {
		return bindingFailure("NAME_NOT_FOUND", "The identity to start fresh does not exist; no agent was launched.", 3)
	}
	return nil
}

// freshDriver is fresh_command's choice (resume.rs:110-136): the remembered
// session's driver, else the preferred one.
func freshDriver(snapshot *core.ResumeSnapshot) *core.DriverName {
	if snapshot.Selected != nil {
		return &snapshot.Selected.Driver
	}
	return snapshot.PreferredDriver
}

// prepareFreshResume is run.rs's fresh path up to the handoff: fresh_command
// relaunches the registered driver; a launch preset that matches the
// remembered session replays its settings, then --model and --effort, and
// its executable and environment (run.rs:259-268, 353-370); the driver must
// take a handoff as first input (run.rs:382-388); a message channel cannot
// carry it (run.rs:389-414). The old launcher is rebound only when it is
// replayed, with the preset's own model (run.rs:747-765); otherwise the
// launch captures its own preset.
func (app application) prepareFreshResume(ctx context.Context, root home.Root, store ports.Store, inv invocation,
	snapshot *core.ResumeSnapshot, stderr io.Writer,
) (runPlan, core.DriverName, *output.Failure) {
	name := string(snapshot.Identity.Name)
	driver := freshDriver(snapshot)
	if driver == nil || !freshRelaunchable(*driver) {
		return runPlan{}, "", bindingFailure("RESUME_UNAVAILABLE", fmt.Sprintf(
			"%s has no remembered driver to start fresh. Launch a command with: %s run -- %s <command>",
			name, flavor.Binary, core.CommandWord(name)), 1)
	}
	request := switchRequestFrom(inv)
	request.name = name
	replay := snapshot.ReplayPreset
	fresh := invocation{path: inv.path, options: map[string]string{}, operands: []string{name, string(*driver)}}
	if profile := snapshot.Profile(); profile != "" {
		fresh.options["profile"] = profile
	}
	if replay != nil {
		if replay.Model != nil {
			fresh.options["model"] = *replay.Model
		}
		if replay.Effort != nil {
			fresh.options["effort"] = *replay.Effort
		}
	}
	for _, option := range []string{"model", "effort"} {
		if inv.has(option) {
			fresh.options[option] = inv.options[option]
		}
	}
	settingsInvalid := bindingFailure("RESUME_SETTINGS_INVALID",
		"The driver cannot use the selected launch settings; no new agent was launched.", 1)
	if *driver == core.DriverAgy && fresh.options["effort"] != "" {
		return runPlan{}, "", settingsInvalid
	}
	if _, ok := initialHandoffMessage(*driver, nil, "TMT driver-switch handoff"); !ok {
		return runPlan{}, "", bindingFailure("RESUME_UNSUPPORTED",
			"The selected driver cannot accept a handoff as first input; no new agent was launched.", 1)
	}
	// A fresh launch keeps the requested channel mode: --channel preflights
	// through prepareRun, then is refused since a handoff cannot use it.
	if value, ok := inv.options["channel"]; ok {
		fresh.options["channel"] = value
	}
	options, words, failure := app.checkFreshOptions(ctx, root, store, inv, snapshot, *driver, stderr)
	if failure != nil {
		return runPlan{}, "", failure
	}
	fresh.operands = append(fresh.operands, words...)
	plan, failure := prepareAgentRun(ctx, root, fresh, runCallerHosts{}, app.providers)
	if failure != nil {
		return runPlan{}, "", failure
	}
	plan.options = options
	if requestedChannelMode(inv) == channelRequired {
		return runPlan{}, "", switchChannelRefusal(request, nil)
	}
	if app.launch == nil {
		return runPlan{}, "", switchLaunchUnavailable()
	}
	plan.binding = bindingSelection{id: snapshot.Identity.ID}
	if replay == nil {
		plan.launcher = string(*driver)
		return plan, *driver, nil
	}
	executable, err := exec.LookPath(replay.Executable)
	if err != nil {
		return runPlan{}, "", bindingFailure("LAUNCH_FAILED", "Could not start the requested command.", 1)
	}
	plan.command.Path = executable
	// Native run.rs: the preset environment first, then providers.toml's.
	plan.command.Env = resumeEnvironment(plan.command.Env, replay.Env)
	if replay.Profile == "" {
		plan.command.Env = invoke.OverlayEnv(plan.command.Env, app.providers.ChildEnvironment(string(*driver)))
	}
	preset := *replay
	plan.rebound = func(binding core.BindingID, owner core.ProcessIncarnation) *ports.LaunchPresetCapture {
		return reboundPreset(preset, binding, owner, nil, request.model, request.effort, app.caller.lookup)
	}
	return plan, *driver, nil
}

// freshRelaunchable names the drivers registry.relaunch starts here.
func freshRelaunchable(driver core.DriverName) bool {
	switch driver {
	case core.DriverClaude, core.DriverCodex, core.DriverGemini, core.DriverAgy, "pi":
		return true
	}
	return false
}

// readFreshResume rereads the snapshot after the preset retention, so the
// bind fences the state the launch actually starts from.
func readFreshResume(ctx context.Context, store ports.Store, id core.IdentityID) (*core.ResumeSnapshot, *output.Failure) {
	selected := string(id)
	return readResumeSnapshot(ctx, store, identitySelection{explicit: &selected}, false)
}
