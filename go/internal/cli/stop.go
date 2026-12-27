//go:build darwin || linux

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/adapters/verifiedstop"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

const stopNoRememberedSession = "TMT did not start this agent and knows no conversation of it, so it was not stopped."

type stopIdentity struct {
	ID   core.IdentityID `json:"id"`
	Name core.Name       `json:"name"`
}

type stopReport struct {
	Identity      stopIdentity `json:"identity"`
	Outcome       string       `json:"outcome"`
	Pane          string       `json:"pane,omitempty"`
	TerminalsLeft []string     `json:"terminalsLeft,omitempty"`
	StillListed   []string     `json:"stillListed,omitempty"`
	PaneReason    string       `json:"-"`
}

func (r stopReport) JSON() any                  { return r }
func (r stopReport) HumanStream() output.Stream { return output.Stdout }
func (r stopReport) ExitStatus() int            { return 0 }

func (r stopReport) Human(w io.Writer) error {
	name := r.Identity.Name
	var message string
	switch r.Outcome {
	case "stopped":
		message = fmt.Sprintf("Stopped %s's agent; its binding and remembered session are kept", name)
		if r.Pane == "closed" {
			message = fmt.Sprintf("Stopped %s's agent and closed its pane; its binding and remembered session are kept", name)
		}
	case "already_ended":
		message = fmt.Sprintf("%s's agent had already ended; nothing was signalled", name)
		if r.Pane == "closed" {
			message = fmt.Sprintf("%s's agent had already ended; closed its pane, nothing was signalled", name)
		} else if r.Pane == "gone" {
			message = fmt.Sprintf("%s's agent had already ended and its pane is gone; nothing was signalled", name)
		}
	default:
		message = fmt.Sprintf("%s has no running agent; nothing to stop", name)
	}
	if err := success(w, message); err != nil {
		return err
	}
	return errors.Join(warnRunningTerminals(w, r.TerminalsLeft), warnStillListed(w, name, r.StillListed))
}

func warnRunningTerminals(w io.Writer, left []string) error {
	if len(left) == 0 {
		return nil
	}
	return warn(w, fmt.Sprintf("its terminals %s were still running; each ends once its member is gone", strings.Join(left, ", ")))
}

// warnTerminalsGoOn is for a remove that stopped nothing.
func warnTerminalsGoOn(w io.Writer, left []string) error {
	if len(left) == 0 {
		return nil
	}
	return warn(w, fmt.Sprintf("its terminals %s still run too; each ends once the terminal of its agent is gone", strings.Join(left, ", ")))
}

func (app application) runStop(ctx context.Context, root home.Root, inv invocation, stderr io.Writer) output.Report {
	if app.store == nil {
		store, err := storage.Open(ctx, root)
		if err != nil {
			return storeOpenFailure(err, bindingFailure("IDENTITY_ERROR", "Could not access member state.", 1))
		}
		app.store = store
		defer func() {
			if err := store.Close(); err != nil {
				_ = warn(stderr, "could not close member state cleanly; inspect identity status before retrying.")
			}
		}()
	}
	selector := inv.operands[0]
	var identity *core.Identity
	var binding *core.Binding
	var resume *core.ResumeSnapshot
	err := app.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		identity, err = core.ResolveIdentity(tx.Identities(), selector)
		if err != nil || identity == nil {
			return err
		}
		binding, err = tx.Bindings().FindByIdentity(identity.ID)
		if err != nil || binding == nil {
			return err
		}
		resume, err = tx.Bindings().ReadResume(identity.ID)
		return err
	})
	if err != nil {
		return bindingFailure("IDENTITY_ERROR", "Could not access member state.", 1)
	}
	if identity == nil {
		return identityMissing(selector)
	}
	// Native stop_command.rs: the same verified stop as identity.stop.
	binder := newBindingCLI(app.store, nil)
	binder.root = root
	waiting := func() {
		if !inv.json {
			_, _ = io.WriteString(stderr, "Waiting for the agent to stop…\n")
		}
	}
	report, fence := app.verifiedStop(ctx, root, binder, inv.has("close"), *identity, binding, resume, waiting, nil, stopChoice{})
	if fence != nil && len(fence.programs) != 0 && app.askPerson(ctx, inv.json, stderr)(
		shellQuestion(fence.programs, identity.Name)) == saidYes {
		report, fence = app.verifiedStop(ctx, root, binder, inv.has("close"), *identity, binding, resume, waiting, nil, stopChoice{seen: fence.seen})
	}
	if failure, ok := report.(*output.Failure); ok && fence != nil && len(fence.programs) != 0 {
		command := "stop"
		if inv.has("close") {
			command += " --close"
		}
		failure.Suggestion = fmt.Sprintf("The user can decide on their own terminal with: %s %s -- %s", flavor.Binary, command, core.CommandWord(string(identity.Name)))
	} else if ok && failure.Suggestion == "" && failure.Code != "IDENTITY_CONFLICT" && failure.Code != "IDENTITY_ERROR" {
		failure.Suggestion = fmt.Sprintf("Quit it in its pane. To delete the member: %s rm --force -- %s", flavor.Binary, core.CommandWord(string(identity.Name)))
	}
	if ended, ok := report.(stopReport); ok && ended.Pane == "kept" {
		return stopRefusal("PANE_NOT_CLOSED", ended.PaneReason)
	}
	return report
}

func (app application) stopWithAuxiliaryCleanup(ctx context.Context, root home.Root, closePane bool,
	identity core.Identity, binding *core.Binding, fence *stopAPIFence,
) output.Report {
	report := app.stopBoundIdentity(ctx, closePane, identity, binding, fence)
	if stopped, ok := report.(stopReport); ok && closePane && binding != nil {
		stopped.TerminalsLeft = pty.CloseOwnedAuxiliaries(ctx, root, identity.ID)
		return stopped
	}
	return report
}

// stopChoice is what a person decided about a stop.
type stopChoice struct {
	now  bool
	seen []string
}

type stopAPIFence struct {
	resume    core.ResumeSnapshot
	signalled bool
	evidence  func(context.Context) core.BindingEvidence
	root      home.Root
	// waiting announces the first wait for the agent to exit (native
	// stop_command.rs, human output only).
	waiting func()
	once    *stopOnce
	// refused is set when once no longer allowed the stop.
	refused bool
	// launched stops a program with no recorded conversation: a plain program,
	// or an agent that never got that far.
	launched bool
	// suspended is set when the agent did not run as the stop began.
	suspended bool
	// now: a person did not want to wait until the agent quits by itself.
	now bool
	// programs run in the member's shell and need a person's yes, for they end
	// with it. seen is what that yes covers, and what the refusal asks about.
	programs, seen []string
}

// stopOnce is a restart's stop: TERM, once more for an agent that was suspended,
// and never KILL, sent only while may still allows it under the binding writer.
type stopOnce struct {
	may func(tx ports.StoreTx) (bool, error)
}

func (app application) stopBoundIdentity(ctx context.Context, closePane bool, identity core.Identity,
	binding *core.Binding, fence *stopAPIFence,
) output.Report {
	stopped := stopReport{Identity: stopIdentity{ID: identity.ID, Name: identity.Name}, Outcome: "not_running"}
	current := *binding // The caller keeps the record it asked about.
	binding = &current
	if binding.PanePID > math.MaxInt32 || binding.Session.Runtime.PID > math.MaxInt32 {
		return stopRefusal("RUNTIME_CONFLICT", fmt.Sprintf(stopUnsure, identity.Name))
	}
	observer := runtime.Observer{Process: process.Runner{}, AcceptSuspended: true}
	expected := runtime.Incarnation{PID: int(binding.Session.Runtime.PID), Start: binding.Session.Runtime.StartIdentity}
	// observer reads a suspended agent as alive; this read tells them apart.
	visible, err := runtime.Observer{Process: observer.Process}.Observe(ctx, expected.PID)
	if err != nil {
		return stopRefusal("PROCESS_ERROR", fmt.Sprintf("%s's process could not be read.", identity.Name))
	}
	// A suspended agent reads no keys: it is stopped by signals alone.
	fence.suspended = visible.State == runtime.Suspended
	if fence.suspended {
		visible.State = runtime.Alive
	}
	switch visible.Match(expected) {
	case runtime.Gone:
		stopped.Outcome = "already_ended"
		if fence.once != nil {
			return app.finishAPIStop(ctx, closePane, stopped, identity, *binding, fence)
		}
		if failure := app.settleStopped(ctx, identity, binding); failure != nil {
			return failure
		}
		return app.finishAPIStop(ctx, closePane, stopped, identity, *binding, fence)
	case runtime.Alive:
	default:
		return stopRefusal("RUNTIME_CONFLICT", fmt.Sprintf(stopUnsure, identity.Name))
	}
	if expected.PID == int(binding.PanePID) {
		return stopRefusal("RUNTIME_CONFLICT", fmt.Sprintf("%s's agent is the pane's own program; ending it would close the pane.", identity.Name))
	}
	if fence.evidence(ctx) != core.BindingActive {
		return stopRefusal("RUNTIME_CONFLICT", fmt.Sprintf(stopUnsure, identity.Name))
	}

	saved := fence.resume.Selected
	err = app.store.Read(ctx, func(tx ports.StoreTx) error {
		_, err := proveAgent(ctx, tx, observer, fence.evidence, *binding)
		return err
	})
	if errors.Is(err, errAgentReplaced) {
		return stopRefusal("IDENTITY_CONFLICT", stopReplaced)
	} else if err != nil {
		if fence.launched {
			return stopRefusal("RUNTIME_CONFLICT", fmt.Sprintf(stopUnsure, identity.Name))
		}
		return stopRefusal("RESUME_UNSUPPORTED", fmt.Sprintf(
			"This %s process may also serve others, so TMT does not stop it for %s.", saved.Driver, identity.Name))
	}

	if fence.launched && binding.Session.PlainProgram != nil && core.ShellCommand(*binding.Session.PlainProgram) {
		tree, err := observer.ProgramTree(ctx, expected)
		if failure := fence.mayEnd(identity.Name, runtime.JobNames(tree), runtime.SeenPrograms(tree), err); failure != nil {
			return failure
		}
	}
	if host := binding.Server.Host; closePane && host != "pty" && host != "tmux" {
		// Asked before the stop, so that a no leaves the agent too. What cannot be
		// read stays open after it.
		if programs, seen, err := closingPanePrograms(ctx, fence.root, identity, *binding); err == nil {
			if failure := fence.mayEnd(identity.Name, programs, seen, nil); failure != nil {
				return failure
			}
		}
	}
	if failure := app.explicitStop(ctx, identity, *binding, fence, observer, expected); failure != nil {
		return failure
	}
	if failure := app.settleStopped(ctx, identity, binding); failure != nil {
		return failure
	}
	// Native stop_identity: an agent alive at the proof is reported stopped.
	stopped.Outcome = "stopped"
	return app.finishAPIStop(ctx, closePane, stopped, identity, *binding, fence)
}

// mayEnd refuses while programs run in the member's shell that no person let
// end with it.
func (f *stopAPIFence) mayEnd(name core.Name, programs, seen []string, err error) *output.Failure {
	switch {
	case err != nil:
		return stopRefusal("PROCESS_ERROR", fmt.Sprintf("What runs in %s's shell could not be read.", name))
	case len(programs) == 0 || !runtime.NewSince(seen, f.seen):
		return nil
	}
	f.programs, f.seen = programs, seen
	return stopRefusal("RUNTIME_CONFLICT", fmt.Sprintf("%s runs in %s's shell and would end with it. Nothing was stopped.",
		strings.Join(programs, ", "), name))
}

// keptShellPrograms are the programs in the shell that a person has in a
// built-in terminal after the member's agent ended there, and what a yes about
// them covers. A terminal whose supervisor or socket is gone cannot be closed, so
// nothing there would end. Any other failed read is an error: what runs there
// would end unasked.
func keptShellPrograms(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding) (programs, seen []string, err error) {
	if binding.Server.Host != "pty" {
		return nil, nil, nil
	}
	read, err := pty.ReadTerminalPrograms(ctx, root, identity, binding)
	switch {
	case err != nil:
		var failure *pty.HostFailure
		if errors.As(err, &failure) && errors.Is(failure.IO, os.ErrNotExist) {
			return nil, nil, nil
		}
		if probe, _, _ := pty.ProbeMember(ctx, root, binding); probe.State == core.EndpointProbeDead {
			return nil, nil, nil
		}
		return nil, nil, err
	case read.Ended || !read.Kept && !read.Silent:
		return nil, nil, nil
	}
	return read.Jobs, read.Seen, nil
}

// paneSettle is how long the shell of a pane may take to start after a stop ended
// the agent there, and paneSettleEnded after an earlier end: what its start files
// run is no person's program.
const (
	paneSettle      = 3 * time.Second
	paneSettleEnded = time.Second
)

// closingPanePrograms are the programs that would end with the member's pane on a
// host with a driver, beside its own agent, and what a yes about them covers.
// None when TMT would not close the pane. A pane whose first process is no shell
// any more, as after exec, is itself such a program.
func closingPanePrograms(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding) (programs, seen []string, err error) {
	closes, err := host.ExternalPaneCloses(ctx, root, process.Runner{}, identity, binding)
	if err != nil || !closes {
		return nil, nil, err
	}
	if binding.PaneIncarnation == nil || binding.PanePID == 0 || binding.PanePID > math.MaxInt32 {
		return nil, nil, runtime.ErrTerminalProcesses
	}
	tree, err := runtime.Observer{Process: process.Runner{}}.ProgramTree(ctx, runtime.Incarnation{PID: int(binding.PanePID), Start: *binding.PaneIncarnation})
	if err != nil {
		return nil, nil, err
	}
	var own []int
	for _, key := range []*core.ProcessIncarnation{binding.Session.Runtime, binding.Session.LaunchOwner} {
		if key != nil && key.PID <= math.MaxInt32 {
			own = append(own, int(key.PID))
		}
	}
	for _, program := range tree {
		// A person may type this command in that very shell. A board there, which
		// starts this command itself, is a program like any other.
		if program.Job && program.PID == os.Getpid() {
			own = append(own, program.PID)
		}
	}
	tree = runtime.WithoutPrograms(tree, own...)
	programs = runtime.JobNames(tree)
	if !core.ShellCommand(tree[0].Name) {
		programs = append([]string{tree[0].Name}, programs...)
	}
	return programs, runtime.SeenPrograms(tree), nil
}

// settledPanePrograms waits a moment for the pane to have nothing that this
// person did not agree to.
func settledPanePrograms(ctx context.Context, fence *stopAPIFence, identity core.Identity, binding core.Binding, settle time.Duration) (programs, seen []string, err error) {
	for until := time.Now().Add(settle); ; {
		programs, seen, err = closingPanePrograms(ctx, fence.root, identity, binding)
		if err != nil || len(programs) == 0 || !runtime.NewSince(seen, fence.seen) || time.Now().After(until) {
			return programs, seen, err
		}
		select {
		case <-ctx.Done():
			return programs, seen, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// settleStopped records the end of an agent whose process is proven gone and
// leaves binding at that record. The agent's own last hooks may have written it
// in between: Claude's SessionEnd leaves it unknown until its launcher ends.
func (app application) settleStopped(ctx context.Context, identity core.Identity, binding *core.Binding) *output.Failure {
	err := app.store.Read(ctx, func(tx ports.StoreTx) error {
		fresh, err := tx.Bindings().FindByIdentity(identity.ID)
		if err == nil && sameAgent(fresh, binding) {
			*binding = *fresh
		}
		return err
	})
	if err == nil && binding.Session.LaunchOwner != nil && binding.Session.Runtime != nil {
		err = settleForeground(ctx, app.store, *binding, "")
	}
	if err != nil {
		return bindingFailure("IDENTITY_ERROR", "Could not mark the recorded agent ended; it may have already stopped.", 1)
	}
	return nil
}

// settleEndedReport waits until the built-in supervisor no longer reports a
// program that has ended, within native STOP_ALLOWANCE (3 s). Until its launcher
// has exited too, that report names a process that its reader finds gone, and so
// proves nothing about the terminal.
func settleEndedReport(ctx context.Context, root home.Root, binding core.Binding) {
	settle, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	pty.SettleEndedProgram(settle, root, binding)
}

func (app application) finishAPIStop(ctx context.Context, closePane bool, stopped stopReport,
	identity core.Identity, binding core.Binding, fence *stopAPIFence,
) output.Report {
	if binding.Server.Host == "pty" {
		// Whatever comes next, a close here or a later remove, reads the report.
		settleEndedReport(ctx, fence.root, binding)
	}
	if !closePane {
		return stopped
	}
	if fence.evidence(ctx) == core.BindingEndpointLost {
		stopped.Pane = "gone"
		return stopped
	}
	if stopped.Outcome == "already_ended" {
		programs, seen, err := keptShellPrograms(ctx, fence.root, identity, binding)
		if failure := fence.mayEnd(identity.Name, programs, seen, err); failure != nil {
			return failure
		}
	}
	if binding.Server.Host == "pty" {
		expected := endedCloseBinding(binding)
		err := app.store.Write(ctx, func(tx ports.StoreTx) error {
			allowed, err := tx.Bindings().CanClosePane(expected, uint64(wallClock{}.NowMs()))
			if err != nil {
				return err
			}
			if !allowed {
				return pty.ErrTerminalUnverified
			}
			return pty.CloseVerifiedMember(ctx, fence.root, identity, expected)
		})
		if err == nil {
			// A remove that follows must find the terminal gone. Not decisive: the
			// close was granted.
			_ = pty.AwaitClosed(ctx, binding)
			stopped.Pane = "closed"
			return stopped
		}
	}
	reason := "its host cannot say whether TMT opened that pane"
	if binding.Server.Host == "tmux" && app.tmux != nil {
		if client, err := app.tmux(); err == nil {
			if opened, err := client.PaneHasLaunchOrigin(ctx, binding, identity); err == nil && !opened {
				reason = "TMT did not open that pane"
			} else if err == nil && binding.Session.LaunchOwner != nil {
				return app.finishStop(ctx, true, stopped, identity, &binding)
			}
		}
	} else if binding.Server.Host != "pty" {
		return app.closeExternalPane(ctx, fence, stopped, identity, binding)
	}
	return stopped.withKeptPane(reason)
}

// closeExternalPane closes a stopped member's own pane through its host driver.
func (app application) closeExternalPane(ctx context.Context, fence *stopAPIFence, stopped stopReport,
	identity core.Identity, binding core.Binding,
) output.Report {
	expected := endedCloseBinding(binding)
	settle := paneSettle
	if stopped.Outcome == "already_ended" {
		settle = paneSettleEnded
	}
	programs, seen, err := settledPanePrograms(ctx, fence, identity, expected, settle)
	if err != nil {
		return stopped.withKeptPane(flavor.Binary + " cannot tell what runs in it")
	}
	if failure := fence.mayEnd(identity.Name, programs, seen, nil); failure != nil {
		if stopped.Outcome == "already_ended" {
			return failure
		}
		// It began while the agent stopped, so nobody was asked about it.
		fence.programs = nil
		return stopped.withKeptPane(strings.Join(programs, ", ") + " runs in it")
	}
	var allowed bool
	err = app.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		allowed, err = tx.Bindings().CanClosePane(expected, uint64(wallClock{}.NowMs()))
		return err
	})
	if err != nil || !allowed {
		return stopped.withKeptPane("the stopped binding could not be confirmed or has a pending launch")
	}
	outcome, err := host.CloseExternalPane(ctx, fence.root, process.Runner{}, identity, expected)
	switch {
	case outcome == host.ExternalPaneClosed:
		stopped.Pane = "closed"
	case outcome == host.ExternalPaneGone:
		stopped.Pane = "gone"
	case outcome == host.ExternalPaneUnsupported:
		return stopped.withKeptPane("its host cannot close a pane")
	case outcome == host.ExternalPaneForeign:
		return stopped.withKeptPane(flavor.Binary + " did not open that pane")
	case err != nil:
		return stopped.withKeptPane("the " + binding.Server.Host + " host could not close it safely")
	default:
		return stopped.withKeptPane("its pane could not be verified")
	}
	return stopped
}

func (app application) finishStop(ctx context.Context, closePane bool, stopped stopReport, identity core.Identity, binding *core.Binding) output.Report {
	if !closePane {
		return stopped
	}
	if binding == nil {
		stopped.Pane = "none"
		return stopped
	}
	if binding.Session.Runtime == nil || binding.Session.LaunchOwner == nil {
		return bindingFailure("RESUME_UNAVAILABLE", stopNoRememberedSession, 1)
	}
	if app.tmux == nil || binding.Server.Host != "tmux" {
		return stopped.withKeptPane("its host cannot close a pane")
	}
	expected := endedCloseBinding(*binding)
	var allowed bool
	err := app.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		allowed, err = tx.Bindings().CanClosePane(expected, uint64(wallClock{}.NowMs()))
		return err
	})
	if err != nil || !allowed {
		return stopped.withKeptPane("the stopped binding could not be confirmed or has a pending launch")
	}
	client, err := app.tmux()
	if err != nil {
		return stopped.withKeptPane("the tmux host is not available")
	}
	// The store read has ended. The adapter rechecks the exact endpoint
	// and both Go ownership markers in tmux before targeting the pane.
	outcome, err := client.CloseOwnedPane(ctx, expected, identity)
	if err != nil {
		return stopped.withKeptPane("the tmux host could not close it safely")
	}
	switch outcome {
	case tmux.PaneClosed:
		stopped.Pane = "closed"
	case tmux.PaneGone:
		stopped.Pane = "gone"
	default:
		return stopped.withKeptPane("its host cannot say whether " + flavor.Binary + " opened that pane")
	}
	return stopped
}

func (r stopReport) withKeptPane(reason string) stopReport {
	r.Pane = "kept"
	left := "%s's agent was stopped, but its pane was left open"
	if r.Outcome == "already_ended" {
		left = "%s's pane was left open"
	}
	r.PaneReason = fmt.Sprintf(left+": %s. Close the pane yourself if you no longer need it.", r.Identity.Name, reason)
	return r
}

func endedCloseBinding(binding core.Binding) core.Binding {
	// EndLaunch changes these three fields. Use the exact settled projection
	// when the binding was originally read before stopping the agent.
	session := binding.Session
	if session.RuntimeState == "running" ||
		session.RuntimeState == "unknown" && session.LastTransition != nil && *session.LastTransition == string(core.LaunchTransitionEnded) {
		return binding.AfterLaunchExit()
	}
	return binding
}

// stopRefusal is native binding_error.rs refusal for a stop: exit 5 for a
// runtime or identity conflict, else 1.
func stopRefusal(code, reason string) *output.Failure {
	status := 1
	if code == "RUNTIME_CONFLICT" || code == "IDENTITY_CONFLICT" {
		status = 5
	}
	return bindingFailure(code, reason, status)
}

func stopTransportFailure(err error) *output.Failure {
	switch {
	case errors.Is(err, verifiedstop.ErrUnverified):
		return bindingFailure("RUNTIME_CONFLICT", "Could not verify the recorded agent or confirm that it exited.", 5)
	case errors.Is(err, verifiedstop.ErrTimedOut):
		return bindingFailure("PROCESS_ERROR", "The agent did not conclusively exit within the stop allowance.", 1)
	default:
		return bindingFailure("PROCESS_ERROR", "Could not complete the verified stop.", 1)
	}
}

const (
	// stopGrace is native explicit.rs GRACE: the wait after the graceful quit
	// and after TERM.
	stopGrace = 10 * time.Second
	// stopAllowance is native STOP_ALLOWANCE: each verified action's bound and
	// the wait after KILL.
	stopAllowance = 3 * time.Second
	// resumedExitWait is what a suspended agent gets for the signal that it
	// received before it went on.
	resumedExitWait = time.Second
	// stopKeyGap is native host/delivery.rs KEY_INPUT_GAP.
	stopKeyGap = 50 * time.Millisecond
	// stopKeyProbe is native explicit.rs STOP_KEY_PROBE: the built-in host's
	// stop-key feature probe.
	stopKeyProbe   = time.Second
	stopChanged    = "TMT cannot be sure whose agent this is now, so it was not stopped."
	stopUnsure     = "TMT cannot be sure that this is still %s's agent."
	stopNotInFront = "Another program is in front of the agent in its terminal, so it was not stopped."
	stopReplaced   = "The member got another agent or terminal before the stop."
)

// stopGracefulQuit is the driver's bounded interactive quit (native
// RuntimeLifecycle::graceful_quit): Claude Escape, /exit, Enter; Codex /quit,
// Enter. Other drivers start at TERM.
func stopGracefulQuit(driver core.DriverName) []ports.KeyStep {
	switch driver {
	case core.DriverClaude:
		return []ports.KeyStep{{Key: "Escape"}, {Literal: "/exit"}, {Key: "Enter"}}
	case core.DriverCodex:
		return []ports.KeyStep{{Literal: "/quit"}, {Key: "Enter"}}
	}
	return nil
}

// explicitStop is native verified_stop/explicit.rs stop: on tmux, the
// driver's graceful quit, each key typed only after the exact process is
// rechecked as the pane's foreground, then a 10 s wait; then at most one TERM
// and one KILL, each re-verified right before its signal, waiting 10 s and
// 3 s. Every action runs under the binding writer after the captured records
// and the binding's ownership are rechecked; the waits run outside it.
func (app application) explicitStop(ctx context.Context, identity core.Identity, binding core.Binding,
	fence *stopAPIFence, observer runtime.Observer, expected runtime.Incarnation,
) *output.Failure {
	stopper := verifiedstop.Stopper{Observer: observer}
	notified := false
	waiting := func() {
		if !notified && fence.waiting != nil {
			fence.waiting()
		}
		notified = true
	}
	// verified is native with_verified_source: one stop action under the
	// binding writer, within STOP_ALLOWANCE.
	verified := func(action func(context.Context) (bool, *output.Failure)) (bool, *output.Failure) {
		var done bool
		var refusal *output.Failure
		err := app.store.Write(ctx, func(tx ports.StoreTx) error {
			bounded, cancel := context.WithTimeout(ctx, stopAllowance)
			defer cancel()
			proven, err := proveAgent(bounded, tx, observer, fence.evidence, binding)
			var unverified verifiedstop.Unverified
			switch {
			case errors.Is(err, errAgentReplaced):
				refusal = stopRefusal("IDENTITY_CONFLICT", stopReplaced)
			case errors.Is(err, errTerminalChanged):
				refusal = stopRefusal("RUNTIME_CONFLICT", stopChanged)
			case errors.Is(err, errAgentUnproven):
				refusal = stopRefusal("RUNTIME_CONFLICT", stopNotInFront)
			case errors.As(err, &unverified), errors.Is(err, verifiedstop.ErrUnverified):
				refusal = stopProcessRefusal(err)
			case err != nil:
				return err
			}
			if refusal != nil || proven.gone {
				return nil
			}
			if fence.once != nil {
				if fence.launched && (proven.resume.Selected != nil || proven.binding.Session.ProviderSessionID != nil) {
					refusal = stopRefusal("IDENTITY_CONFLICT", stopReplaced)
					return nil
				}
				if may, err := fence.once.may(tx); err != nil || !may {
					fence.refused = err == nil
					refusal = stopRefusal("IDENTITY_CONFLICT", "The agent began another turn before the stop.")
					return err
				}
			}
			done, refusal = action(bounded)
			return nil
		})
		if err != nil {
			return false, bindingFailure("IDENTITY_ERROR", "Could not access member state.", 1)
		}
		return done, refusal
	}
	// exited is native explicit.rs exited: verified liveness, refusing what
	// it cannot verify.
	exited := func(ctx context.Context) (bool, *output.Failure) {
		alive, err := stopper.Live(ctx, expected)
		if err != nil {
			return false, stopProcessRefusal(err)
		}
		return !alive, nil
	}
	foregroundChanged := func() *output.Failure {
		return stopRefusal("RUNTIME_CONFLICT", stopNotInFront)
	}

	// tmux proves the pane's foreground itself; the built-in host's
	// supervisor proves it for each key (#7252). Other hosts, and an older
	// supervisor, start at TERM.
	var keys []ports.KeyStep
	if fence.once == nil && !fence.launched && !fence.suspended && !fence.now {
		keys = stopGracefulQuit(fence.resume.Selected.Driver)
	}
	tmuxQuit := keys != nil && binding.Server.Host == "tmux" && app.tmux != nil
	builtinQuit := false
	if keys != nil && binding.Server.Host == "pty" {
		probe, cancel := context.WithTimeout(ctx, stopKeyProbe)
		builtinQuit = pty.StopKeys(probe, fence.root, identity, binding)
		cancel()
	}
	if tmuxQuit || builtinQuit {
		var client tmux.Client
		if tmuxQuit {
			var err error
			if client, err = app.tmux(); err != nil {
				return foregroundChanged()
			}
		}
		pane := ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID}
		// The pane is still scrolled after Escape: no quit command can reach
		// the agent, so the stop goes on with TERM.
		scrolled := false
		for i, key := range keys {
			if i > 0 {
				select {
				case <-ctx.Done():
					return stopProcessRefusal(verifiedstop.ErrTimedOut)
				case <-time.After(stopKeyGap):
				}
			}
			sent, refusal := verified(func(ctx context.Context) (bool, *output.Failure) {
				if builtinQuit {
					return app.builtinStopKey(ctx, identity, binding, fence, expected, key, exited, foregroundChanged)
				}
				tty, err := client.WorkspacePaneTTY(ctx, pane)
				if err != nil {
					return false, foregroundChanged()
				}
				if !verifiedstop.Foreground(tty, expected.PID) || ctx.Err() != nil {
					return false, foregroundChanged()
				}
				if err := client.SendQuitKey(ctx, pane, key); tmux.NotTyped(err) {
					scrolled = true
				} else if err != nil {
					return false, bindingFailure("PROCESS_ERROR", err.Error(), 1)
				}
				return true, nil
			})
			if refusal != nil {
				return refusal
			}
			if !sent {
				return nil
			}
			if scrolled {
				break
			}
		}
		if !scrolled {
			waiting()
			switch err := stopper.WaitExit(ctx, expected, stopGrace); {
			case err == nil:
				return nil
			case errors.Is(err, verifiedstop.ErrTimedOut):
			default:
				return stopProcessRefusal(err)
			}
		}
	}

	type phase struct {
		signal    verifiedstop.Signal
		allowance time.Duration
	}
	phases := []phase{{verifiedstop.Term, stopGrace}, {verifiedstop.Kill, stopAllowance}}
	if fence.now {
		phases[0].allowance = stopAllowance
	}
	if binding.Session.PlainProgram != nil {
		// What closing its terminal sends: a shell ignores TERM.
		phases = append([]phase{{verifiedstop.Hangup, stopAllowance}}, phases...)
	}
	last := len(phases) - 1
	if fence.once != nil {
		last = 0 // A restart ends nothing by force.
	}
	if fence.suspended {
		if fence.once == nil {
			// Restoring its terminal suspends it again, for it is in the background.
			phases[0].allowance = stopAllowance
		}
		// macOS drops a signal that a Go program catches when it comes while the
		// program is stopped. One that goes on and stays gets it once more.
		first := phases[0]
		first.allowance = resumedExitWait
		phases = append([]phase{first}, phases...)
		last++
	}
	for i, phase := range phases {
		sent, refusal := verified(func(ctx context.Context) (bool, *output.Failure) {
			sent, err := stopper.Send(ctx, expected, phase.signal)
			fence.signalled = fence.signalled || sent
			if err != nil {
				return false, stopProcessRefusal(err)
			}
			if sent && phase.signal != verifiedstop.Kill && (i == 0 || !fence.suspended) {
				// A suspended process takes the signal only once it goes on. One
				// that has ended by now needs nothing: the wait below decides.
				// Without its terminal's foreground it would stop again when it
				// restores the screen; the built-in supervisor gives it back.
				if !fence.suspended || binding.Server.Host != "pty" || pty.ResumeTerminal(ctx, fence.root, identity, binding) != nil {
					_, _ = stopper.Send(ctx, expected, verifiedstop.Continue)
				}
			}
			return sent, nil
		})
		if refusal != nil {
			return refusal
		}
		if !sent {
			return nil
		}
		waiting()
		switch err := stopper.WaitExit(ctx, expected, phase.allowance); {
		case err == nil:
			return nil
		case errors.Is(err, verifiedstop.ErrTimedOut) && i < last:
		default:
			return stopProcessRefusal(err)
		}
	}
	return nil
}

// stopProcessRefusal is native StopRefusal::process.
func stopProcessRefusal(err error) *output.Failure {
	reason := err.Error()
	var unverified verifiedstop.Unverified
	switch {
	case errors.Is(err, verifiedstop.ErrTimedOut):
		reason = "The agent did not end in time"
	case errors.As(err, &unverified):
	case errors.Is(err, verifiedstop.ErrUnverified):
		reason = verifiedstop.Unverified{Observation: verifiedstop.Unreadable}.Error()
	}
	return stopRefusal("PROCESS_ERROR", reason+".")
}

// builtinStopKey is native explicit.rs builtin_key: one quit key on the
// built-in host after the same exact-process recheck as tmux. The supervisor
// types it only while that process leads the terminal's foreground group.
func (app application) builtinStopKey(ctx context.Context, identity core.Identity, binding core.Binding,
	fence *stopAPIFence, expected runtime.Incarnation, key ports.KeyStep,
	exited func(context.Context) (bool, *output.Failure),
	foregroundChanged func() *output.Failure,
) (bool, *output.Failure) {
	stopKey, command := ptyprotocol.StopKeyCommand, key.Literal
	switch key.Key {
	case "Escape":
		stopKey, command = ptyprotocol.StopKeyEscape, ""
	case "Enter":
		stopKey, command = ptyprotocol.StopKeyEnter, ""
	}
	result, err := pty.StopKey(ctx, fence.root, identity, binding, expected, stopKey, command)
	if err != nil {
		return false, bindingFailure("RECONCILIATION_FAILED", err.Error(), 1)
	}
	switch result {
	case ptyprotocol.StopKeyTyped:
		return true, nil
	case ptyprotocol.StopKeyReplaced:
		if gone, refusal := exited(ctx); refusal == nil && gone {
			return false, nil
		}
	}
	return false, foregroundChanged()
}
