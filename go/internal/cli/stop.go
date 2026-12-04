//go:build darwin || linux

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/adapters/verifiedstop"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const stopNoRememberedSession = "The member has no recorded agent session, so its process cannot be proven; no agent was stopped."

type stopIdentity struct {
	ID   core.IdentityID `json:"id"`
	Name core.Name       `json:"name"`
}

type stopReport struct {
	Identity      stopIdentity `json:"identity"`
	Outcome       string       `json:"outcome"`
	Pane          string       `json:"pane,omitempty"`
	TerminalsLeft []string     `json:"terminalsLeft,omitempty"`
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
		}
	default:
		message = fmt.Sprintf("%s has no running agent; nothing to stop", name)
	}
	if err := success(w, message); err != nil {
		return err
	}
	return warnRunningTerminals(w, r.TerminalsLeft)
}

func warnRunningTerminals(w io.Writer, left []string) error {
	if len(left) == 0 {
		return nil
	}
	return warn(w, fmt.Sprintf("its terminals %s were still running; each ends once its member is gone", strings.Join(left, ", ")))
}

func (app application) runStop(ctx context.Context, root home.Root, inv invocation) (report output.Report) {
	if app.store == nil {
		store, err := storage.Open(ctx, root)
		if err != nil {
			return bindingFailure("IDENTITY_ERROR", "Could not access member state.", 1)
		}
		app.store = store
		defer func() {
			if err := store.Close(); err != nil {
				if _, failed := report.(*output.Failure); !failed {
					report = bindingFailure("CLEANUP_ERROR", "Could not clean up command resources. Effects may already have occurred.", 1)
				}
			}
		}()
	}
	selector := inv.operands[0]
	var identity *core.Identity
	var binding *core.Binding
	var remembered bool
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
		resume, err := tx.Bindings().ReadResume(identity.ID)
		remembered = resume != nil && resume.Selected != nil
		return err
	})
	if err != nil {
		return bindingFailure("IDENTITY_ERROR", "Could not access member state.", 1)
	}
	if identity == nil {
		return identityMissing(selector)
	}
	if binding != nil && !remembered {
		return bindingFailure("RESUME_UNAVAILABLE", stopNoRememberedSession, 1)
	}
	report = app.stopWithAuxiliaryCleanup(ctx, root, inv.has("close"), *identity, binding, nil)
	if ended, ok := report.(stopReport); ok && ended.Pane == "kept" {
		return bindingFailure("PANE_NOT_CLOSED", ended.PaneReason, 1)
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

type stopAPIFence struct {
	resume    core.ResumeSnapshot
	signalled bool
	evidence  func(context.Context) core.BindingEvidence
	root      home.Root
}

func (app application) stopBoundIdentity(ctx context.Context, closePane bool, identity core.Identity,
	binding *core.Binding, fence *stopAPIFence,
) output.Report {
	stopped := stopReport{Identity: stopIdentity{ID: identity.ID, Name: identity.Name}, Outcome: "not_running"}
	if binding == nil || binding.Session.Runtime == nil {
		return app.finishStop(ctx, closePane, stopped, identity, binding)
	}
	if binding.Session.RuntimeState == "ended" && fence == nil {
		stopped.Outcome = "already_ended"
		return app.finishStop(ctx, closePane, stopped, identity, binding)
	}
	if binding.PanePID > math.MaxInt32 || binding.Session.Runtime.PID > math.MaxInt32 {
		return stopRefused()
	}
	var client tmux.Client
	var err error
	observer := runtime.Observer{Process: process.Runner{}}
	if fence == nil {
		if binding.Server.Host != "tmux" || app.tmux == nil || binding.Session.LaunchOwner == nil {
			return stopRefused()
		}
		client, err = app.tmux()
		if err != nil {
			return stopRefused()
		}
		observer.Process = client.Process
	}
	expected := runtime.Incarnation{PID: int(binding.Session.Runtime.PID), Start: binding.Session.Runtime.StartIdentity}
	visible, err := observer.Observe(ctx, expected.PID)
	if err != nil {
		return bindingFailure("PROCESS_ERROR", "Could not observe the recorded agent.", 1)
	}
	if visible.Match(expected) == runtime.Gone {
		if fence != nil {
			stopped.Outcome = "already_ended"
			return app.finishAPIStop(ctx, closePane, stopped, identity, *binding, fence)
		}
		if err := settleForeground(ctx, app.store, *binding, ""); err != nil {
			return bindingFailure("IDENTITY_ERROR", "Could not mark the recorded agent ended.", 1)
		}
		stopped.Outcome = "already_ended"
		return app.finishStop(ctx, closePane, stopped, identity, binding)
	}
	if visible.Match(expected) != runtime.Alive {
		if fence != nil {
			return bindingFailure("RUNTIME_CONFLICT", "The old agent is suspended or its process could not be verified.", 1)
		}
		return stopRefused()
	}
	if expected.PID == int(binding.PanePID) {
		if fence != nil {
			return bindingFailure("RUNTIME_CONFLICT", "The agent is the pane process; stopping it would close the pane.", 1)
		}
		return stopRefused()
	}
	if fence != nil && fence.evidence(ctx) != core.BindingActive {
		return bindingFailure("RUNTIME_CONFLICT", "The old agent is alive but its pane ownership is no longer verified.", 1)
	}

	stopper := verifiedstop.Stopper{Observer: observer}
	ref := ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID}
	prove := func(ctx context.Context) (runtime.Incarnation, error) {
		if fence != nil {
			saved := fence.resume.Selected
			if fence.evidence(ctx) != core.BindingActive ||
				saved.Driver == core.DriverCodex && saved.Mode != "embedded" {
				return runtime.Incarnation{}, nil
			}
			return observer.MainInPane(ctx, expected.PID, int(binding.PanePID), string(saved.Driver))
		}
		probe, err := client.ProbeBinding(ctx, ref)
		if err != nil {
			return runtime.Incarnation{}, err
		}
		provider, err := observer.ProveBoundMain(ctx, identity, *binding, probe)
		return provider.Incarnation, err
	}
	if main, err := prove(ctx); err != nil || main != expected {
		if fence != nil {
			saved := fence.resume.Selected
			return bindingFailure("RESUME_UNSUPPORTED", fmt.Sprintf(
				"The %s driver cannot prove a private main foreground for this %s runtime; shared/channel servers are not stopped.",
				saved.Driver, saved.Mode), 1)
		}
		return stopRefused()
	}

	// Serialize the final proof and one TERM with binding replacement.
	// Wait only after releasing SQLite's writer so the owner can settle.
	var pending verifiedstop.Pending
	err = app.store.Write(ctx, func(tx ports.StoreTx) error {
		if fence != nil {
			recorded, err := tx.Bindings().ReadResume(identity.ID)
			if err != nil {
				return err
			}
			if !reflect.DeepEqual(recorded, &fence.resume) {
				return bindingFailure("IDENTITY_CONFLICT", "The member's saved identity, binding or session changed before the stop.", 5)
			}
		}
		fresh, err := tx.Bindings().FindByIdentity(identity.ID)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(fresh, binding) {
			return bindingFailure("IDENTITY_CONFLICT", "The agent's binding changed before stop.", 5)
		}
		all, err := tx.Bindings().List()
		if err != nil {
			return err
		}
		for _, other := range all {
			if other.ID != binding.ID && other.Session.Runtime != nil && *other.Session.Runtime == *binding.Session.Runtime {
				return stopRefused()
			}
		}
		pending, err = stopper.Request(ctx, expected, int(binding.PanePID), prove)
		if fence != nil {
			fence.signalled = pending.Signalled()
		}
		return err
	})
	if err != nil {
		var failure *output.Failure
		if errors.As(err, &failure) {
			return failure
		}
		return stopTransportFailure(err)
	}
	if err := pending.Wait(ctx); err != nil {
		return stopTransportFailure(err)
	}
	if fence == nil || binding.Session.LaunchOwner != nil {
		if err := settleForeground(ctx, app.store, *binding, ""); err != nil {
			return bindingFailure("IDENTITY_ERROR", "Could not mark the recorded agent ended; it may have already stopped.", 1)
		}
	}
	stopped.Outcome = "already_ended"
	if pending.Signalled() {
		stopped.Outcome = "stopped"
	}
	if fence != nil {
		return app.finishAPIStop(ctx, closePane, stopped, identity, *binding, fence)
	}
	return app.finishStop(ctx, closePane, stopped, identity, binding)
}

func (app application) finishAPIStop(ctx context.Context, closePane bool, stopped stopReport,
	identity core.Identity, binding core.Binding, fence *stopAPIFence,
) output.Report {
	if binding.Server.Host == "pty" {
		_, _ = workspace.ForgetBuiltinMember(ctx, fence.root, identity.ID, uint64(wallClock{}.NowMs()))
	}
	if !closePane {
		return stopped
	}
	if fence.evidence(ctx) == core.BindingEndpointLost {
		stopped.Pane = "gone"
		return stopped
	}
	if binding.Server.Host == "pty" {
		// Native verified_stop: the supervisor may still report the program
		// the stop just ended; the close reads the settled report, waited
		// for within STOP_ALLOWANCE (3 s).
		settle, cancel := context.WithTimeout(ctx, 3*time.Second)
		pty.SettleEndedProgram(settle, fence.root, binding)
		cancel()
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
		reason = "its host cannot close a pane"
	}
	return stopped.withKeptPane(reason)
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
	r.PaneReason = fmt.Sprintf("%s's agent was stopped, but its pane was left open: %s. Close the pane yourself if you no longer need it.", r.Identity.Name, reason)
	return r
}

func endedCloseBinding(binding core.Binding) core.Binding {
	// EndLaunch changes these three fields. Use the exact settled projection
	// when the binding was originally read before stopping the agent.
	expected := binding
	if expected.Session.RuntimeState == "running" {
		ended := "ended"
		expected.Session.RuntimeState = ended
		expected.Session.LastTransition = &ended
		expected.Session.PlainProgram = nil
	}
	return expected
}

func stopRefused() *output.Failure {
	return bindingFailure("RUNTIME_CONFLICT", "Could not verify a private main foreground for the recorded agent. Nothing was signalled.", 5)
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
