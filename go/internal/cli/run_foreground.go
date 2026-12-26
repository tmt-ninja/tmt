//go:build darwin || linux

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"os/signal"
	"reflect"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const foregroundStartupBudget = 3 * time.Second

// A computer that is too busy to prove and record a running agent within
// foregroundStartupBudget gets more tries, further apart and each with more
// time. Without the record the member counts as not running, while its agent
// works in the pane (#9066).
const (
	foregroundRecordWithin = 5 * time.Minute
	foregroundRecordBudget = 10 * time.Second
	foregroundRecordFirst  = time.Second
	foregroundRecordMost   = 15 * time.Second
)

// nextRecordWait is the pause after a try that failed. It doubles, and a random
// part keeps the members of a whole team from trying in step.
func nextRecordWait(last time.Duration) time.Duration {
	base := max(foregroundRecordFirst, min(2*last, foregroundRecordMost))
	return base + rand.N(base/2)
}

func (app application) launchForeground(ctx context.Context, root home.Root, store ports.Store,
	entry bindingEntry, plan runPlan, stdout, stderr io.Writer,
) int {
	app.store = store
	if app.operationLaunch != nil && entry.identity != nil {
		app.operationLaunch.identity = entry.identity.ID
	}
	var processSpawned, processReaped, launchStoreClosed bool
	// A switch reports each refusal with what it did (native run_command.rs
	// launch_failure); every other launch publishes the refusal unchanged.
	refuse := func(failure *output.Failure) int {
		failure = calledOff(ctx, failure)
		if plan.launchFailure != nil {
			failure = plan.launchFailure(failure, processSpawned)
		}
		return app.refuseLaunch(stdout, stderr, failure)
	}
	if entry.binding == nil || entry.identity == nil {
		return refuse(bindingUnverified())
	}
	builtin := entry.binding.Server.Host == "pty"
	var runner ports.Process = process.Runner{}
	var probeBinding func(context.Context, ports.PaneRef) (core.EndpointProbe, error)
	if builtin {
		probeBinding = func(ctx context.Context, _ ports.PaneRef) (core.EndpointProbe, error) {
			return observePTYBinding(ctx, root, *entry.binding)
		}
	} else if entry.binding.Server.Host != "tmux" {
		// An approved external host (native Host::for_server).
		probeBinding = externalForegroundProbe(root, *entry.binding)
	} else {
		if app.tmux == nil {
			return refuse(bindingUnverified())
		}
		client, err := app.tmux()
		if err != nil {
			return refuse(bindingUnverified())
		}
		runner, probeBinding = client.Process, startClient(client).ProbeBinding
	}
	app.caller.probe = probeBinding
	pane := ports.PaneRef{Server: entry.binding.Server.Socket, PaneID: entry.binding.PaneID}
	probe, err := probeBinding(ctx, pane)
	if state, _ := core.EvaluateBinding(*entry.identity, entry.binding, probe); err != nil || state != core.BindingActive {
		return refuse(bindingUnverified())
	}

	// Native can_admit (run_command/run.rs:548-605) is the liveness gate
	// before every launch intent; storage keeps only the exact-row fence.
	canAdmit, failure := foregroundLaunchAdmission(ctx, store, &entry, plan.resume != nil, stderr)
	if failure != nil {
		return refuse(failure)
	}
	plan.admissionOff = !canAdmit
	if plan.plain {
		return app.launchPlainForeground(ctx, root, store, entry, plan, refuse, stdout, stderr)
	}
	// Native run.rs updates the pane cosmetics (badge, border hint) right
	// after can_admit, before the channel lease and the launch intent.
	if plan.options == nil {
		return refuse(startOptionsUnavailable())
	}
	if err := plan.options.folder.enter(&plan.command); err != nil {
		return refuse(bindingFailure("LAUNCH_FAILED", fmt.Sprintf("Could not enter the folder %s. No agent was launched.",
			core.CommandWord(plan.options.folder.path)), 1))
	}
	if folder := plan.options.folder.path; folder != "" && !builtin {
		// For a built-in terminal the command that opens it says so.
		_, _ = fmt.Fprintln(stderr, startsInText(entry.identity.Name, folder))
	}
	app.refreshForegroundPane(ctx, root, entry, stderr)
	prepared, err := app.prepareHookLaunchWithResume(ctx, root, *entry.binding, plan.provider, plan.command, !plan.claudeChannel, plan.resume, plan.binding.resume)
	command, intent, hooksInstalled := prepared.Spec, prepared.Intent, prepared.HooksInstalled
	if err == nil && prepared.HooksUnavailable != nil {
		// Native run.rs:643-655: the one diagnostic, then the original command.
		reason := strings.NewReplacer("\r", " ", "\n", " ").Replace(prepared.HooksUnavailable.Error())
		if plan.fileSettings {
			reason = "provider launch preparation failed"
		}
		_ = warn(stderr, flavor.Binary+": session-only Digest hooks unavailable for this launch: "+reason+"; continuing with the original command.")
	}
	if err != nil || intent == nil {
		var typed *core.RequestFailure
		if errors.As(err, &typed) && typed != nil {
			return refuse(resumeOutputFailure(typed))
		}
		if plan.resume != nil && (err == nil || errors.Is(err, errHookLaunchChanged)) {
			return refuse(resumeConflict())
		}
		if errors.Is(err, errHookLaunchChanged) {
			// Native begin_launch_observation refusal (run.rs:752-760).
			return refuse(bindingFailure("RUNTIME_CONFLICT",
				"The binding changed before launch. No new agent was launched; inspect the member and rerun this command.", 1))
		}
		failure := bindingFailure("RUN_LAUNCH_FAILED", "Could not prepare the provider launch intent. No agent was launched.", 1)
		return refuse(failure)
	}
	var lease *channel.CodexLaunchLease
	var claudeLease *channel.ClaudeLease
	var piLease *channel.PiLease
	var foreground core.ProcessIncarnation
	observer := runtime.Observer{Process: runner}
	if plan.codexChannel != nil {
		lease, err = enrollCodexLaunch(ctx, runner, root, entry, probe, intent, *plan.codexChannel)
		if err != nil {
			// Native supervisor.rs :183-188: an enrollment that failed is
			// retired at once, and a retirement that fails is told.
			if line := channel.CodexSupervisorLine(err, true); line != "" {
				_, _ = fmt.Fprintln(stderr, line)
			}
			return refuse(channelLaunchFailure(err))
		}
		defer func() {
			if !processSpawned || processReaped {
				err = lease.Withdraw()
			} else {
				err = lease.Close()
			}
			// Native supervisor.rs withdraw :272 and Drop :279: one bare
			// stderr line with the teardown's own text.
			if line := channel.CodexSupervisorLine(err, false); line != "" {
				_, _ = fmt.Fprintln(stderr, line)
			}
		}()
		command = lease.Command()
		command.Env = invoke.OverlayEnv(command.Env, []string{home.EnvHome + "=" + root.Dir})
	}
	if plan.claudeChannel {
		claudeLease, err = enrollClaudeLaunch(ctx, runner, root, entry, probe, intent, command)
		if err != nil {
			return refuse(claudeEnrollmentFailure(err))
		}
		defer func() {
			if processSpawned && !processReaped {
				return
			}
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			if err := claudeLease.Withdraw(cleanup); err != nil {
				_ = warn(stderr, "could not clean up the Claude message channel; inspect before retrying")
			}
		}()
		command = claudeLease.Command()
	}
	if plan.piChannel {
		piLease, err = enrollPiLaunch(ctx, runner, root, entry, probe, intent, command)
		if err != nil {
			return refuse(piChannelFailure(err))
		}
		defer func() {
			if processSpawned && !processReaped {
				return
			}
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			if err := piLease.Withdraw(cleanup); err != nil {
				_ = warn(stderr, "could not clean up the Pi message channel; inspect before retrying")
			}
		}()
		command = piLease.Command()
	}
	if app.headless() {
		if intent.Driver != core.DriverCodex || !builtin || lease != nil {
			return refuse(headlessUnsupported(string(intent.Driver)))
		}
		if command, failure = headlessCommand(entry.binding.PaneID, command, intent.Resume); failure != nil {
			return refuse(failure)
		}
	}
	var npmLauncher *codex.NpmLauncher
	var inspectionErr error
	if intent.Driver == core.DriverCodex {
		npmLauncher, inspectionErr = codex.InspectNpmLauncher(command)
	}
	// Except in a built-in terminal (process.StartAgent), keep the child in
	// the invoking shell's foreground process group. The
	// terminal delivers Ctrl-C to the group, and the CLI waits for the child
	// to provide the command's exit status. Ctrl-Z and fg keep shell control.
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	defer signal.Stop(interrupts)
	// Native run_command/run.rs refreshes the committed server before
	// spawning the foreground. Built-in capture follows member confirmation.
	if plan.autoNameNotice != "" {
		_, _ = fmt.Fprintln(stderr, flavor.Binary+": "+plan.autoNameNotice)
	}
	if err := ctx.Err(); err != nil {
		return refuse(bindingFailure("INTERRUPTED", "Interrupted before launching the agent.", 1))
	}
	if err := recordStartOptions(ctx, store, *entry.binding, intent.Owner, plan.options, uint64(wallClock{}.NowMs())); err != nil {
		return refuse(startOptionsUnavailable())
	}
	if failure := stillThisStart(ctx, store, *entry.binding, &intent.Owner, uint64(wallClock{}.NowMs())); failure != nil {
		return refuse(failure)
	}
	held := process.HoldChildSignals()
	defer held.Release()
	child := exec.Command(command.Path, command.Args...)
	child.Dir, child.Env = command.Dir, command.Env
	child.Stdin, child.Stdout, child.Stderr = app.stdin, stdout, stderr
	releaseTerminal, err := process.StartAgent(child, app.stdin, builtin)
	if err != nil {
		app.retireFailedAutoLaunch(ctx, plan, stderr)
		return refuse(bindingFailure("LAUNCH_FAILED", "Could not start the requested command.", 1))
	}
	defer releaseTerminal()
	held.Forward(child.Process)
	processSpawned = true
	ctx = agentStarted(ctx)
	app.recordLaunchPreset(ctx, store, *entry.binding, intent.Owner, plan, stderr)
	app.recordHeadless(ctx, store, entry.identity.ID, stderr)
	startup, cancel := context.WithTimeout(ctx, foregroundStartupBudget)
	defer cancel()
	// Capture the exact owned child before Wait can reap it. An early
	// resume exit uses this evidence for pending settlement, not delivery.
	directChannel := (lease != nil || claudeLease != nil) && npmLauncher == nil && inspectionErr == nil
	freshPlain := intent.Resume == nil && lease == nil && claudeLease == nil &&
		(intent.Driver == core.DriverClaude || intent.Driver == core.DriverCodex || intent.Driver == core.DriverAgy)
	plainDirect := freshPlain && npmLauncher == nil && inspectionErr == nil
	plainOwned := ownedChildIsForeground(*intent, lease != nil || claudeLease != nil || piLease != nil,
		npmLauncher != nil || inspectionErr != nil)
	// Native Pi retains the incarnation of its directly owned foreground, fresh
	// or resumed (admission.rs admit_foreground is the same for both).
	// The hook adapter verifies startup separately, including the scope and version.
	piDirect := intent.Driver == "pi" && lease == nil && claudeLease == nil
	var owned runtime.Observation
	var ownedForeground core.ProcessIncarnation
	if directChannel || plainDirect || piDirect || intent.Resume != nil && npmLauncher == nil && inspectionErr == nil {
		owned, _ = observer.ObserveOwnedChild(startup, child.Process)
		for until := time.Now().Add(foregroundRecordBudget); plainOwned && owned.State == runtime.Unknown &&
			ctx.Err() == nil && time.Now().Before(until); {
			// Nothing may wait on the child before it was seen once.
			again, stop := context.WithDeadline(ctx, until)
			owned, _ = observer.ObserveOwnedChild(again, child.Process)
			stop()
			if owned.State == runtime.Unknown {
				time.Sleep(25 * time.Millisecond)
			}
		}
		if owned.Incarnation.Valid() && owned.Incarnation.PID == child.Process.Pid {
			ownedForeground = core.ProcessIncarnation{PID: uint64(owned.Incarnation.PID), StartIdentity: owned.Incarnation.Start}
		}
		if directChannel {
			foreground = ownedForeground
		}
	}
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	var admitted *core.Binding
	var admissionFailure *output.Failure
	var waited error
	var waitDone bool
	// Native admit_foreground admits the one observation of the owned child
	// (admission.rs:61-62, :172-186): a child already Stopped is recorded
	// with record_stopped_launch and never polled for liveness. A channel
	// launch proves its lease only from a running foreground, and an npm
	// launcher's child is not the provider, so both stay on the loop.
	if lease == nil && claudeLease == nil && piLease == nil && npmLauncher == nil && inspectionErr == nil &&
		!plan.admissionOff && (intent.Driver == core.DriverClaude || intent.Driver == core.DriverCodex) {
		admitted = admitStoppedChild(ctx, store, *intent, owned, child.Process.Pid, plan.channelChoice)
	}
	// Native run.rs:900-918: a fresh Codex lease records the exact owned
	// child even when it already exited (foreground_started, with the thread
	// it proves, if any), and admit_foreground finishes it with client_exit
	// keyed on that lease session (admission.rs:168-174). Nothing waits on
	// the child yet, so it stays this exact unreaped incarnation.
	if lease != nil && directChannel && intent.Resume == nil && !plan.admissionOff &&
		owned.State == runtime.UnreapedZombie && ownedForeground.PID != 0 {
		foreground = ownedForeground
		thread, err := lease.ForegroundExited(ctx, ownedForeground)
		if err != nil {
			thread = ""
			_ = warn(stderr, flavor.Binary+": "+codexEnrollmentUnconfirmed)
		}
		if admitted, err = admitObservedChild(ctx, store, *intent, ownedForeground, child.Process.Pid,
			ports.LaunchExited, plan.channelChoice, thread); err != nil {
			_ = warn(stderr, flavor.Binary+": could not commit foreground admission.")
		}
	}
	// Only now may anything reap the child: the admissions above use the
	// exact unreaped incarnation observed before Wait (run.rs:868-918).
	exited := make(chan error, 1)
	// A late try to record the agent never holds up its exit.
	running, ended := context.WithCancel(ctx)
	defer ended()
	go func() {
		exited <- child.Wait()
		ended()
	}()
	if lease != nil || claudeLease != nil || piLease != nil {
		defer func() {
			processReaped = child.ProcessState != nil && foreground.PID != 0 &&
				reapedForegroundGone(ctx, foreground, child.Process.Pid, observer.Observe)
		}()
	}
	// An invalid npm shim still runs, without any path to direct admission.
	// undecided says that the last try ended without an answer: it ran out of
	// time or met a busy store. Only such a launch is tried again.
	undecided := (plainOwned || piDirect) && !plan.admissionOff
	var undecidedErr error
	recordUntil := time.Now().Add(foregroundRecordWithin)
	var late bool
	var pause time.Duration
observeLaunch:
	for inspectionErr == nil && admitted == nil {
		if startup.Err() != nil {
			if !undecided || ctx.Err() != nil || !time.Now().Before(recordUntil) {
				break
			}
			cancel()
			pause = nextRecordWait(pause)
			select {
			case waited = <-exited:
				waitDone = true
				break observeLaunch
			case <-ctx.Done():
				break observeLaunch
			case <-time.After(pause):
			}
			late = true
			startup, cancel = context.WithTimeout(running, foregroundRecordBudget)
			tick.Reset(foregroundRecordFirst)
		}
		select {
		case waited = <-exited:
			waitDone = true
			break observeLaunch
		default:
		}
		var main core.ProcessIncarnation
		if directChannel {
			if owned.State != runtime.Alive || foreground.PID == 0 {
				break
			}
			main = foreground
		} else if piDirect || plainOwned {
			if owned.State != runtime.Alive || ownedForeground.PID == 0 {
				break
			}
			probe, probeErr := probeBinding(startup, pane)
			state, observed := core.EvaluateBinding(*entry.identity, entry.binding, probe)
			undecided = probeErr != nil
			if probeErr == nil && state == core.BindingActive && observed.Incarnation != nil &&
				*observed.Incarnation == *entry.binding.PaneIncarnation {
				current, err := observer.Observe(startup, child.Process.Pid)
				undecided = err != nil || current.State == runtime.Unknown
				if err == nil && current.Match(owned.Incarnation) == runtime.Alive {
					main = ownedForeground
				}
			}
		} else {
			var refused bool
			main, refused = app.observeForeground(startup, observer, entry, pane, child.Process.Pid, intent, npmLauncher, stderr)
			if refused {
				break observeLaunch
			}
		}
		if main.PID != 0 {
			select {
			case waited = <-exited:
				waitDone = true
				break observeLaunch
			default:
			}
			foreground = main
			var thread string
			admitCtx := startup
			if lease != nil {
				admitCtx = ctx
				thread, err = lease.ForegroundStarted(ctx, main)
				if err != nil || thread == "" {
					// Native run.rs:900-918: a lease that cannot record the
					// foreground reports it and the launch is still admitted,
					// without a lease session; a resume proves its exact thread.
					_ = warn(stderr, flavor.Binary+": "+codexEnrollmentUnconfirmed)
					if thread = ""; intent.Resume != nil {
						break
					}
				}
			}
			if claudeLease != nil {
				admitCtx = ctx
				if err := claudeLease.ForegroundStarted(ctx, main); err != nil {
					_ = warn(stderr, "could not prove the Claude message-channel foreground; automatic delivery is not established")
					break
				}
			}
			if piLease != nil {
				admitCtx = ctx
				if err := piLease.ForegroundStarted(ctx, main); err != nil {
					_ = warn(stderr, "could not prove the Pi message-channel foreground; automatic delivery is not established")
					break
				}
			}
			if plan.admissionOff {
				// Native admit_foreground with can_admit false admits nothing.
				break
			}
			admitted, err = app.admitHookLaunchWithChannel(admitCtx, late, intent, main, thread, plan.channelChoice)
			if admitted == nil && (piDirect || plainOwned) {
				if admissionUndecided(err) {
					// Each further write waits longer.
					undecided, undecidedErr = true, err
					cancel()
					continue
				}
				if undecidedErr != nil {
					// The write that seemed to fail may have been committed.
					admitted = recordedLaunch(ctx, store, entry.identity.ID, intent.Owner, main)
				}
			}
			if plan.resume != nil && admitted == nil {
				admissionFailure = resumeAdmissionFailure(err)
			}
			break
		}
		select {
		case waited = <-exited:
			waitDone = true
			break observeLaunch
		case <-startup.Done():
		case <-tick.C:
		}
	}
	cancel()
	tick.Stop()
	if !waitDone && admitted == nil && admissionFailure == nil && undecidedErr != nil && plan.resume != nil {
		admissionFailure = resumeAdmissionFailure(undecidedErr)
	}
	if !waitDone && admitted == nil && admissionFailure == nil {
		// Native observes the unreaped child before anything waits on it
		// (child.observe_runtime, run.rs:868-900), so a command that exits at
		// once is admitted as an unreaped zombie and finished, never reported
		// as unrecorded. Go's Wait goroutine may reap it first; a child that
		// is no longer running is collected here and finishes like one whose
		// exit this loop saw.
		if observed, err := observer.Observe(context.WithoutCancel(ctx), child.Process.Pid); err == nil &&
			(observed.State == runtime.Gone || observed.State == runtime.UnreapedZombie) {
			waited, waitDone = <-exited, true
		}
	}
	// Native run.rs:941-952: a start hook can race the foreground admission,
	// so the admitted (or hook-committed) session takes this launch's preset
	// while this exact owner still holds the binding. Native has no deadline
	// of its own here, only storage's busy handling; the write uses the same
	// 3 s post-launch bound as this foreground's other store writes after
	// the startup context (settleFreshReapedLaunch, the plain admission).
	associate, stopAssociate := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	if err := store.Write(associate, func(tx ports.StoreTx) error {
		return tx.Bindings().AssociateAdmittedLaunchPreset(*entry.binding, intent.Owner, admitted)
	}); err != nil {
		_ = warn(stderr, flavor.Binary+": could not associate this launch preset with its admitted session.")
	}
	stopAssociate()
	var closeErr error
	if admitted != nil && plan.closeStore != nil {
		closeErr = plan.closeStore()
		// Close releases the database even when checkpointing fails.
		launchStoreClosed = true
	}
	if (lease != nil || claudeLease != nil || builtin) && admitted != nil {
		if launchStoreClosed {
			err = closeErr
		}
		// Native publishes channel readiness only for a Running admission.
		if lease != nil && err == nil && admitted.Session.RuntimeState == "running" {
			ready, stop := context.WithTimeout(ctx, 5*time.Second)
			var fresh core.EndpointProbe
			fresh, err = probeBinding(ready, pane)
			if err == nil {
				if err = lease.ForegroundAdmitted(ready, *entry.identity, *admitted, fresh); err != nil {
					// Native run.rs:966-971 foreground_admitted's own note.
					_ = warn(stderr, flavor.Binary+": "+codexReadinessUnpublished)
					err = nil
				}
			}
			stop()
		}
		if err != nil {
			_ = warn(stderr, "could not finish launch admission; inspect before retrying")
		}
		if builtin && err == nil {
			if err := pty.ConfirmMemberLaunch(ctx, root, *admitted, *entry.identity); err != nil {
				_ = warn(stderr, "the agent was launched, but its background readiness receipt failed")
			} else {
				_, _ = workspace.CaptureBuiltinEvent(ctx, root)
			}
		}
	} else if closeErr != nil {
		_ = warn(stderr, "could not close launch state before waiting; the command will not be restarted")
	}
	if admitted != nil {
		app.refreshRuntimePaneBadge(ctx, root, *admitted, true)
	}
	// Native run.rs: only after this exact child was admitted Running, with
	// launch storage closed, the agent naming starts beside the wait.
	var naming *agentNaming
	if !waitDone && launchStoreClosed && closeErr == nil && admitted != nil &&
		admitted.Session.RuntimeState == "running" && admitted.Session.Runtime != nil && *admitted.Session.Runtime == foreground {
		naming = startAgentNaming(ctx, root, agentNameLaunch{identity: admitted.IdentityID, binding: *admitted,
			owner: intent.Owner, child: foreground})
	}
	if !waitDone {
		if admitted == nil && admissionFailure == nil {
			// Native run.rs:936-940 reports it through diagnostic(), naming tmt.
			why := "command started, but runtime ownership could not be recorded; automatic delivery is not established."
			if late && errors.Is(err, errHookLaunchChanged) {
				why = "command started, but another command changed this member before its agent was recorded; automatic delivery is not established."
			}
			_ = warn(stderr, flavor.Binary+": "+why)
		}
		var request usageSampleRequest
		if launchStoreClosed && closeErr == nil && admitted != nil &&
			admitted.Session.RuntimeState == "running" && admitted.Session.Runtime != nil &&
			*admitted.Session.Runtime == foreground && admitted.Session.LaunchOwner != nil &&
			*admitted.Session.LaunchOwner == intent.Owner {
			request = usageSampleRequest{Identity: admitted.IdentityID, Binding: admitted.ID,
				OwnerPID: intent.Owner.PID, OwnerStart: intent.Owner.StartIdentity}
		}
		waited = waitForegroundUsage(ctx, exited, root, app.hookFlusherExecutable, request, stderr)
	}
	// The child has ended and given the terminal back, so a cleanup failure
	// can be said; any other naming outcome is silent.
	if naming != nil {
		if cleanupFailed, _ := naming.finish(agentNameFinishWithin); cleanupFailed {
			_ = warn(stderr, flavor.Binary+": could not clean up the process that named this agent; it may still be running.")
		}
	}
	status, verified := exactResumeWaitStatus(child.ProcessState, waited)
	// Native admit_foreground returns before any child admission or exit
	// record when can_admit is false (admission.rs:108-129).
	// A fresh Pi without a channel is admitted the same way
	// (admission.rs:168-174; storage recordPiExit).
	freshPi := piDirect && piLease == nil && intent.Resume == nil
	if (plainDirect || freshPi) && admitted == nil && verified && !plan.admissionOff {
		if err := settleFreshReapedLaunch(ctx, store, *intent, ownedForeground, child.Process.Pid); err != nil {
			_ = warn(stderr, "could not record the reaped launch; inspect identity status before retrying")
		}
	}
	if intent.Resume != nil && verified {
		markedStale, settleErr := finishResumeState(ctx, root, store, launchStoreClosed, *intent, admitted, ownedForeground,
			child.Process.Pid, status, hooksInstalled, plan.channelChoice, observer.Observe)
		if settleErr != nil {
			_ = warn(stderr, "could not settle the remembered resume after exit; inspect identity status before retrying")
		} else if markedStale {
			name := entry.identity.Name
			_ = warn(stderr, fmt.Sprintf("%s did not start: %s ended with exit status %d before it opened the conversation. The conversation is kept.",
				name, intent.Driver, status))
			hint := "when the cause is fixed, run: " + resumeCommand(name)
			if plan.options.folder.elsewhere {
				hint = "Claude finds this conversation only from the folder it began in, and that is not this one. Go to that folder, then run: " + resumeCommand(name)
			}
			_ = clistyle.WriteHint(stderr, outputTerminal(stderr), hint)
		}
	}
	if admissionFailure != nil {
		return refuse(admissionFailure)
	}
	if admitted != nil && child.ProcessState != nil {
		replaced, err := finishLaunchState(ctx, root, store, launchStoreClosed, *admitted, intent.Driver, child.Process.Pid, observer.Observe)
		switch {
		case storage.IsNewerSchema(err):
			_ = warn(stderr, "command exited, but a newer "+flavor.Binary+" upgraded identity storage while it ran, so this exit was not recorded; no command was retried.")
			_ = clistyle.WriteHint(stderr, outputTerminal(stderr), "to continue this pane's remembered session, use the current "+flavor.Binary+": "+flavor.Binary+" resume")
		case err != nil:
			_ = warn(stderr, "command exited, but its final state could not be stored; no command was retried.")
		case replaced && !app.restarting(ctx, root, admitted.IdentityID):
			_ = warn(stderr, "command exited, but its final state was not stored because this launch no longer owns the identity's binding; no command was retried.")
		}
		app.refreshRuntimePaneBadge(context.WithoutCancel(ctx), root, *admitted, true)
	}
	exit := process.ForegroundExit(waited)
	if app.headless() {
		if reason := afterRunner(ctx, root, entry.binding.PaneID, exit, stderr); reason != "" && app.operationLaunch != nil {
			app.operationLaunch.refusal = bindingFailure("HEADLESS_FAILED", reason, exit)
		}
	}
	return exit
}

// A generic wait error cannot authorize a stale mark. Read ordinary status
// directly from the reaped process, and prove matching signal status separately.
func exactResumeWaitStatus(state *os.ProcessState, waited error) (uint32, bool) {
	if state == nil {
		return 0, false
	}
	if code := state.ExitCode(); code >= 0 {
		return uint32(code), true
	}
	var actual *exec.ExitError
	if errors.As(waited, &actual) && actual.ProcessState == state {
		if code := process.ForegroundExit(waited); code > 128 {
			return uint32(code), true
		}
	}
	return 0, false
}

// Native run_command/channel.rs foreground_started and foreground_admitted
// notes, with ChannelError::Enrollment's text (runtime/channel.rs:374-376).
const (
	codexEnrollmentUnconfirmed = "could not record the command's process in its channel enrollment " +
		"(The channel enrollment could not be recorded.); the enrollment stays unconfirmed."
	codexReadinessUnpublished = "command admitted, but channel readiness could not be published " +
		"(The channel enrollment could not be recorded.); its enrollment stays unready and the command keeps running."
)

// ownedChildIsForeground is native run.rs:868-900 for a launch without a
// channel lease: child_evidence is the owned child's own observation unless
// an npm launcher owner proves a foreground behind it, so a Claude, Codex or
// Agy foreground, fresh or resumed, is admitted as the exact owned child
// (spawned pid and start identity), never identified by its process name
// (an exec-style wrapper keeps another name). A resumed Agy is owned this
// way on tmux only.
func ownedChildIsForeground(intent hookLaunchIntent, leased, npm bool) bool {
	if leased || npm {
		return false
	}
	switch intent.Driver {
	case core.DriverClaude, core.DriverCodex:
		return true
	case core.DriverAgy:
		return intent.Resume == nil || intent.Expected.Server.Host == "tmux"
	}
	return false
}

// admissionUndecided says that recording a running agent failed for a reason
// that can pass, not because another command changed the member.
func admissionUndecided(err error) bool {
	var typed *core.RequestFailure
	return err != nil && !errors.As(err, &typed) && !errors.Is(err, errHookLaunchChanged)
}

// recordedLaunch reads back whether this launch's exact agent is recorded as
// running.
func recordedLaunch(ctx context.Context, store ports.Store, id core.IdentityID, owner, child core.ProcessIncarnation) *core.Binding {
	var current *core.Binding
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		current, err = tx.Bindings().FindByIdentity(id)
		return err
	}); err != nil || current == nil {
		return nil
	}
	if session := current.Session; session.RuntimeState == "running" && session.Runtime != nil && *session.Runtime == child &&
		session.LaunchOwner != nil && *session.LaunchOwner == owner {
		return current
	}
	return nil
}

func settleFreshReapedLaunch(ctx context.Context, store ports.Store, intent hookLaunchIntent,
	owned core.ProcessIncarnation, childPID int,
) error {
	_, err := admitObservedChild(ctx, store, intent, owned, childPID, ports.LaunchExited, new(false), "")
	return err
}

// admitStoppedChild is admit_foreground's Stopped arm: the exact owned child
// observed stopped before admission is recorded, Unknown, with its owner.
// Any other observation admits nothing here.
func admitStoppedChild(ctx context.Context, store ports.Store, intent hookLaunchIntent,
	owned runtime.Observation, childPID int, channel *bool,
) *core.Binding {
	if owned.State != runtime.Suspended || !owned.Incarnation.Valid() {
		return nil
	}
	child := core.ProcessIncarnation{PID: uint64(owned.Incarnation.PID), StartIdentity: owned.Incarnation.Start}
	admitted, _ := admitObservedChild(ctx, store, intent, child, childPID, ports.LaunchStopped, channel, "")
	return admitted
}

// admitObservedChild records the exact owned child in the state native
// admission observed it in before anything waited on it.
func admitObservedChild(ctx context.Context, store ports.Store, intent hookLaunchIntent,
	owned core.ProcessIncarnation, childPID int, observed ports.LaunchObserved, channel *bool, leaseSession string,
) (*core.Binding, error) {
	if childPID <= 0 || owned.PID != uint64(childPID) || owned.StartIdentity == "" {
		return nil, nil
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	var admitted *core.Binding
	err := store.Write(finish, func(tx ports.StoreTx) error {
		var err error
		admitted, err = tx.Bindings().AdmitLaunch(ports.LaunchAdmission{
			Intent: intent, Runtime: owned, ObservedAtMs: uint64(wallClock{}.NowMs()),
			Channel: channel, Observed: observed, LeaseSession: leaseSession,
		})
		return err
	})
	return admitted, err
}

func finishResumeState(ctx context.Context, root home.Root, store ports.Store, closed bool, intent hookLaunchIntent,
	admitted *core.Binding, owned core.ProcessIncarnation, childPID int, status uint32, hooksInstalled bool,
	channel *bool, observe func(context.Context, int) (runtime.Observation, error),
) (bool, error) {
	if !closed {
		return settleExactResume(ctx, store, intent, admitted, owned, childPID, status, hooksInstalled, channel, observe)
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	opened, err := storage.Open(finish, root)
	if err != nil {
		return false, err
	}
	markedStale, err := settleExactResume(finish, opened, intent, admitted, owned, childPID, status, hooksInstalled, channel, observe)
	return markedStale, errors.Join(err, opened.Close())
}

// settleExactResume settles the remembered resume after its provider exited;
// channel is the resume's explicit choice (nil when flagless), recorded with
// an exit before admission as native admission.rs:295.
func settleExactResume(ctx context.Context, store ports.Store, intent hookLaunchIntent, admitted *core.Binding,
	owned core.ProcessIncarnation, childPID int, status uint32, hooksInstalled bool, channel *bool,
	observe func(context.Context, int) (runtime.Observation, error),
) (bool, error) {
	settled := owned
	if admitted != nil {
		if admitted.Session.Runtime == nil {
			return false, nil
		}
		settled = *admitted.Session.Runtime
	}
	if settled.PID == 0 || settled.StartIdentity == "" ||
		(admitted == nil && settled.PID != uint64(childPID)) ||
		!reapedForegroundGone(ctx, settled, childPID, observe) {
		return false, nil
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	var markedStale bool
	err := store.Write(finish, func(tx ports.StoreTx) error {
		var err error
		markedStale, err = tx.Bindings().SettleResumeLaunch(ports.ResumeLaunchExit{
			Intent: intent, Runtime: settled, ExitStatus: status, HooksInstalled: hooksInstalled,
			ObservedAtMs: uint64(wallClock{}.NowMs()), BeforeAdmission: admitted == nil, Channel: channel,
		})
		return err
	})
	return markedStale && err == nil, err
}

func finishLaunchState(ctx context.Context, root home.Root, store ports.Store, closed bool, binding core.Binding, driver core.DriverName, launchedPID int,
	observe func(context.Context, int) (runtime.Observation, error),
) (bool, error) {
	if closed {
		finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		opened, err := storage.Open(finish, root)
		if err != nil {
			return false, err
		}
		replaced, err := settleReapedForeground(finish, opened, binding, driver, launchedPID, observe)
		return replaced, errors.Join(err, opened.Close())
	}
	return settleReapedForeground(ctx, store, binding, driver, launchedPID, observe)
}

func settleReapedForeground(ctx context.Context, store ports.Store, binding core.Binding, driver core.DriverName, launchedPID int,
	observe func(context.Context, int) (runtime.Observation, error),
) (bool, error) {
	recorded := binding.Session.Runtime
	if recorded != nil && !reapedForegroundGone(ctx, *recorded, launchedPID, observe) {
		return false, nil
	}
	return recordForegroundExit(ctx, store, binding, driver)
}

// Wait proves only the process we started exited. A distinct provider needs
// its own Gone observation before settling the binding or withdrawing a lease.
func reapedForegroundGone(ctx context.Context, recorded core.ProcessIncarnation, launchedPID int,
	observe func(context.Context, int) (runtime.Observation, error),
) bool {
	if recorded.PID == uint64(launchedPID) {
		return true
	}
	if recorded.PID == 0 || recorded.PID > math.MaxInt32 {
		return false
	}
	expected := runtime.Incarnation{PID: int(recorded.PID), Start: recorded.StartIdentity}
	proof, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	state, err := observe(proof, expected.PID)
	return err == nil && proof.Err() == nil && state.Match(expected) == runtime.Gone
}

func settleForeground(ctx context.Context, store ports.Store, binding core.Binding, driver core.DriverName) error {
	_, err := recordForegroundExit(ctx, store, binding, driver)
	return err
}

// A lost compare-and-set is silent when a hook already ended this exact launch.
func recordForegroundExit(ctx context.Context, store ports.Store, binding core.Binding, driver core.DriverName) (bool, error) {
	session := binding.Session
	if session.LaunchOwner == nil || session.Runtime == nil {
		return false, errors.New("admitted foreground lacks recorded incarnations")
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	var replaced bool
	err := store.Write(finish, func(tx ports.StoreTx) error {
		repo := tx.Bindings()
		expected := binding
		codexLifecycle := driver == core.DriverCodex
		agyLifecycle := driver == core.DriverAgy
		claudeLifecycle := driver == core.DriverClaude
		if session.PlainProgram == nil && (codexLifecycle || agyLifecycle || claudeLifecycle || session.ProviderSessionID == nil) {
			current, err := repo.FindByIdentity(binding.IdentityID)
			if err != nil {
				return err
			}
			if current != nil && current.Session.ProviderSessionID != nil && current.Session.LastTransition != nil {
				observed := current.Session
				transition := *observed.LastTransition
				runningTransition := transition == "started" || transition == "resumed"
				if codexLifecycle {
					switch core.CodexHookKind(transition) {
					case core.CodexHookCleared, core.CodexHookCompacted, core.CodexHookForked:
						runningTransition = true
					}
				}
				// Native run_command/run.rs::finish ends the exact owned
				// child after Agy continues into Running, keeping its key.
				if agyLifecycle && (transition == "cleared" || transition == "ended") {
					runningTransition = true
				}
				// SessionEnd leaves the exact provider process attached until Wait reaps it.
				hookEnded := (codexLifecycle || claudeLifecycle) && observed.RuntimeState == "unknown" && transition == "ended"
				if runningTransition && observed.RuntimeState == "running" || hookEnded {
					enriched := binding
					enriched.Session.ProviderSessionID = observed.ProviderSessionID
					enriched.Session.LastTransition = observed.LastTransition
					if codexLifecycle || hookEnded {
						enriched.Session.RuntimeState = observed.RuntimeState
						if observed.StartRefusal == nil {
							enriched.Session.StartRefusal = nil
						}
					}
					if reflect.DeepEqual(enriched, *current) {
						expected = enriched
					}
				}
			}
		}
		if session.PlainProgram != nil {
			// A start hook replaced the admitted plain program in this same
			// process and owner (native refused_start keeps both), so finish
			// ends that agent's exact binding (run.rs finish, record_launched_exit).
			current, err := repo.FindByIdentity(binding.IdentityID)
			if err != nil {
				return err
			}
			if current != nil && current.Session.PlainProgram == nil && current.Session.RuntimeState == "running" &&
				current.Session.ProviderSessionID != nil && current.Session.Runtime != nil && *current.Session.Runtime == *session.Runtime &&
				current.Session.LaunchOwner != nil && *current.Session.LaunchOwner == *session.LaunchOwner {
				claimed := binding
				claimed.Session = current.Session
				if reflect.DeepEqual(claimed, *current) {
					expected = claimed
				}
			}
		}
		written, err := repo.EndLaunch(ports.LaunchEnd{
			Expected: expected, Owner: *session.LaunchOwner, Runtime: *session.Runtime,
			ObservedAtMs: uint64(wallClock{}.NowMs()),
		})
		if err != nil || written {
			return err
		}
		current, err := repo.FindByIdentity(binding.IdentityID)
		if err != nil {
			return err
		}
		replaced = current == nil || current.ID != binding.ID || current.Session.RuntimeState != "ended" ||
			current.Session.Runtime == nil || *current.Session.Runtime != *session.Runtime ||
			current.Session.LaunchOwner == nil || *current.Session.LaunchOwner != *session.LaunchOwner
		return nil
	})
	return replaced, err
}

func (app application) observeForeground(ctx context.Context, observer runtime.Observer, entry bindingEntry,
	pane ports.PaneRef, child int, intent *hookLaunchIntent, npmLauncher *codex.NpmLauncher, stderr io.Writer,
) (core.ProcessIncarnation, bool) {
	if app.caller.probe == nil {
		return core.ProcessIncarnation{}, false
	}
	observed, err := observer.Observe(ctx, child)
	if err != nil || observed.State != runtime.Alive || observed.Incarnation.PID != child || !observed.Incarnation.Valid() {
		return core.ProcessIncarnation{}, false
	}
	probe, err := app.caller.probe(ctx, pane)
	if err != nil {
		return core.ProcessIncarnation{}, false
	}
	launcher := core.ProcessIncarnation{PID: uint64(child), StartIdentity: observed.Incarnation.Start}
	if npmLauncher != nil {
		provider, err := npmLauncher.ProveForeground(ctx, observer, *entry.identity, *entry.binding, probe, intent.Owner, launcher)
		// Native #7359: evidence that can never become the selected launcher
		// ends the observation; TMT_NPM_LAUNCH_DEBUG=1 names the step.
		var refusal *codex.NpmForegroundRefusal
		if errors.As(err, &refusal) {
			if value, _ := invoke.LookupEnv("TMT_NPM_LAUNCH_DEBUG"); value == "1" {
				_ = warn(stderr, flavor.Binary+": "+refusal.Error())
			}
			return core.ProcessIncarnation{}, true
		}
		if err != nil || provider.Name != string(intent.Driver) || !provider.Incarnation.Valid() {
			return core.ProcessIncarnation{}, false
		}
		return core.ProcessIncarnation{PID: uint64(provider.Incarnation.PID), StartIdentity: provider.Incarnation.Start}, false
	}
	proven, err := observer.ProveLaunchChild(ctx, *entry.identity, *entry.binding, probe, launcher, intent.Driver)
	if err != nil || !proven {
		return core.ProcessIncarnation{}, false
	}
	return launcher, false
}

// retireFailedAutoLaunch is native run.rs:820-840 after a spawn failure:
// nothing ran, so a temporary automatic identity this run created is
// retired; a failure only warns.
func (app application) retireFailedAutoLaunch(ctx context.Context, plan runPlan, stderr io.Writer) {
	if plan.retireFailedAuto == nil {
		return
	}
	if err := plan.retireFailedAuto(context.WithoutCancel(ctx)); err != nil {
		_ = warn(stderr, flavor.Binary+": could not retire the failed launch's temporary identity; inspect it before retrying.")
	}
}

// Native run.rs refreshes the committed marker before spawning. Only tmux
// also refreshes workspace state and can display a border hint.
func (app application) refreshForegroundPane(ctx context.Context, root home.Root, entry bindingEntry, stderr io.Writer) {
	if entry.binding.Server.Host == "pty" {
		return
	}
	update := paneBadgeUpdate{binding: entry.binding, identity: *entry.identity, hint: true, explicit: true}
	if hint, err := app.updatePaneBadge(ctx, root, &update); err != nil {
		_ = warn(stderr, "identity bound, but its cosmetic badge could not be updated")
	} else if hint {
		writePaneBorderHint(stderr, entry.binding)
	}
	if entry.binding.Server.Host == "tmux" {
		app.refreshBoundWorkspace(ctx, root, entry.binding.Server)
	}
}

// launchPlainForeground is native run.rs for a command no driver claims
// (claim None, NoLifecycle): no launch observation, hook coordinates or
// channel; the exact owned child is admitted with its plain_program
// (admission.rs admit_foreground), the preset is captured like any fresh
// launch, and after Wait the exact child is settled ended (run.rs finish).
func (app application) launchPlainForeground(ctx context.Context, root home.Root, store ports.Store,
	entry bindingEntry, plan runPlan, refuse func(*output.Failure) int, stdout, stderr io.Writer,
) int {
	observer := runtime.Observer{Process: process.Runner{}}
	self, err := observer.Observe(ctx, os.Getpid())
	if err != nil || self.State != runtime.Alive || self.Incarnation.PID != os.Getpid() || !self.Incarnation.Valid() {
		return refuse(bindingFailure("RUN_LAUNCH_FAILED", "Could not prepare the provider launch intent. No agent was launched.", 1))
	}
	owner := core.ProcessIncarnation{PID: uint64(self.Incarnation.PID), StartIdentity: self.Incarnation.Start}
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	defer signal.Stop(interrupts)
	app.refreshForegroundPane(ctx, root, entry, stderr)
	if plan.autoNameNotice != "" {
		_, _ = fmt.Fprintln(stderr, flavor.Binary+": "+plan.autoNameNotice)
	}
	if err := ctx.Err(); err != nil {
		return refuse(bindingFailure("INTERRUPTED", "Interrupted before launching the agent.", 1))
	}
	if failure := stillThisStart(ctx, store, *entry.binding, nil, uint64(wallClock{}.NowMs())); failure != nil {
		return refuse(failure)
	}
	builtin := entry.binding.Server.Host == "pty"
	held := process.HoldChildSignals()
	defer held.Release()
	child := exec.Command(plan.command.Path, plan.command.Args...)
	child.Dir, child.Env = plan.command.Dir, plan.command.Env
	child.Stdin, child.Stdout, child.Stderr = app.stdin, stdout, stderr
	releaseTerminal, err := process.StartAgent(child, app.stdin, builtin)
	if err != nil {
		app.retireFailedAutoLaunch(ctx, plan, stderr)
		return refuse(bindingFailure("LAUNCH_FAILED", "Could not start the requested command.", 1))
	}
	defer releaseTerminal()
	ctx = agentStarted(ctx)
	held.Forward(child.Process)
	app.recordLaunchPreset(ctx, store, *entry.binding, owner, plan, stderr)
	// Native run.rs startup_live: a built-in launch first gives the owned
	// child one second (child.startup_exit) to exit during startup. An exit
	// there is reaped (wait_timeout), so observe_runtime finds no owned
	// child and nothing is admitted; any other host counts as live.
	startupLive := true
	var reaped bool
	var reapedErr error
	if builtin {
		early, stop := context.WithTimeout(ctx, time.Second)
		for early.Err() == nil {
			observed, _ := observer.ObserveOwnedChild(early, child.Process)
			if observed.State == runtime.UnreapedZombie || observed.State == runtime.Gone {
				startupLive, reaped, reapedErr = false, true, child.Wait()
				break
			}
			select {
			case <-early.Done():
			case <-time.After(25 * time.Millisecond):
			}
		}
		stop()
	}
	// Native observe_runtime: the owned child before Wait can reap it,
	// within one three-second deadline.
	startup, cancel := context.WithTimeout(ctx, foregroundStartupBudget)
	var owned runtime.Observation
	for !reaped {
		owned, _ = observer.ObserveOwnedChild(startup, child.Process)
		if owned.State != runtime.Unknown || startup.Err() != nil {
			break
		}
		select {
		case <-startup.Done():
		case <-time.After(25 * time.Millisecond):
		}
	}
	cancel()
	var admitted *core.Binding
	outcome := map[runtime.State]ports.PlainOutcome{runtime.Alive: ports.PlainRunning,
		runtime.Suspended: ports.PlainStopped, runtime.UnreapedZombie: ports.PlainExited}[owned.State]
	runtimeChild := core.ProcessIncarnation{PID: uint64(owned.Incarnation.PID), StartIdentity: owned.Incarnation.Start}
	if outcome != 0 && owned.Incarnation.PID == child.Process.Pid && owned.Incarnation.Valid() && !plan.admissionOff {
		admit, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		err := store.Write(admit, func(tx ports.StoreTx) error {
			var err error
			admitted, err = tx.Bindings().AdmitPlainLaunch(ports.PlainAdmission{Expected: *entry.binding, Owner: owner,
				Runtime: runtimeChild, PlainProgram: plan.plainProgram, Outcome: outcome, ObservedAtMs: uint64(wallClock{}.NowMs())})
			return err
		})
		stop()
		if err != nil {
			admitted = nil
			_ = warn(stderr, flavor.Binary+": could not commit foreground admission: "+err.Error())
		}
	}
	// Native diagnostic() names tmt as the source of each warning.
	if admitted == nil && startupLive {
		_ = warn(stderr, flavor.Binary+": command started, but runtime ownership could not be recorded; automatic delivery is not established.")
	}
	// Native run.rs:941-952 runs for a plain program too: a start hook that
	// replaced it, or raced this admission, gives its session this launch's
	// preset while this exact owner still holds the binding.
	associate, stopAssociate := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	if err := store.Write(associate, func(tx ports.StoreTx) error {
		return tx.Bindings().AssociateAdmittedLaunchPreset(*entry.binding, owner, admitted)
	}); err != nil {
		_ = warn(stderr, flavor.Binary+": could not associate this launch preset with its admitted session.")
	}
	stopAssociate()
	if admitted != nil {
		app.refreshRuntimePaneBadge(ctx, root, *admitted, true)
	}
	// Native host.notify_launch_ready: a live built-in member becomes ready,
	// then recoverable through the built-in workspace event.
	// Go's receipt needs the admitted binding; native notifies without one.
	if builtin && startupLive && admitted != nil {
		if err := pty.ConfirmMemberLaunch(ctx, root, *admitted, *entry.identity); err != nil {
			_ = warn(stderr, flavor.Binary+": the agent was launched, but its background readiness receipt failed: "+err.Error())
		} else {
			_, _ = workspace.CaptureBuiltinEvent(ctx, root)
		}
	}
	// Native run.rs:954-965 closes launch storage before waiting, so a
	// suspended or long-running program never holds the database; the
	// settlement after the exit opens it again.
	storeClosed := false
	if plan.closeStore != nil {
		storeClosed = true
		if err := plan.closeStore(); err != nil {
			_ = warn(stderr, flavor.Binary+": could not close launch state before waiting; the command will not be restarted.")
		}
	}
	settleStore := func(settle func(ports.Store) error) error {
		if !storeClosed {
			return settle(store)
		}
		open, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		opened, err := storage.Open(open, root)
		if err != nil {
			return err
		}
		return errors.Join(settle(opened), opened.Close())
	}
	waited := reapedErr
	if !reaped {
		waited = child.Wait()
	}
	if admitted != nil && outcome == ports.PlainStopped && child.ProcessState != nil {
		// Native finish ends a stopped launch through record_launched_exit,
		// which clears plain_program: the exited admission without one.
		err := settleStore(func(store ports.Store) error {
			end, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer stop()
			return store.Write(end, func(tx ports.StoreTx) error {
				_, err := tx.Bindings().AdmitPlainLaunch(ports.PlainAdmission{Expected: *admitted, Owner: owner,
					Runtime: runtimeChild, Outcome: ports.PlainExited, ObservedAtMs: uint64(wallClock{}.NowMs())})
				return err
			})
		})
		if err != nil {
			_ = warn(stderr, "could not settle the exited runtime; inspect identity status before retrying")
		}
		app.refreshRuntimePaneBadge(context.WithoutCancel(ctx), root, *admitted, true)
	} else if admitted != nil && outcome == ports.PlainRunning && child.ProcessState != nil {
		if err := settleStore(func(store ports.Store) error { return settleForeground(ctx, store, *admitted, "") }); err != nil {
			_ = warn(stderr, "could not settle the exited runtime; inspect identity status before retrying")
		}
		app.refreshRuntimePaneBadge(context.WithoutCancel(ctx), root, *admitted, true)
	}
	return process.ForegroundExit(waited)
}
