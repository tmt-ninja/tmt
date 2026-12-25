package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type unbindReport struct {
	server   *core.ServerEvidence
	badge    *paneBadgeUpdate
	Unbound  bool            `json:"unbound"`
	ID       core.IdentityID `json:"id"`
	Name     core.Name       `json:"name"`
	Pane     string          `json:"pane"`
	Lifetime core.Lifetime   `json:"lifetime"`
	Retired  bool            `json:"retired"`
	// StillListed names the lists of saved members that still hold it.
	StillListed []string `json:"stillListed,omitempty"`
}

func (r unbindReport) workspaceServer() *core.ServerEvidence { return r.server }

func (r unbindReport) paneBadge() *paneBadgeUpdate { return r.badge }

func (r unbindReport) JSON() any                  { return r }
func (r unbindReport) HumanStream() output.Stream { return output.Stdout }
func (r unbindReport) ExitStatus() int            { return 0 }
func (r unbindReport) Human(w io.Writer) error {
	ending := "saved offline"
	if r.Retired {
		ending = "retired"
	}
	if err := success(w, fmt.Sprintf("Unbound '%s' from pane %s; identity %s", r.Name, r.Pane, ending)); err != nil {
		return err
	}
	return warnStillListed(w, r.Name, r.StillListed)
}

func (app application) runUnbind(ctx context.Context, root home.Root) output.Report {
	report := app.unbindCaller(ctx, root)
	if failure, ok := report.(*output.Failure); ok && failure != nil && failure.Code == "PANE_NOT_FOUND" && app.outsideMembersHere(root) {
		worded := *failure
		worded.Message = outsideMembers + ". Nothing was unbound."
		return &worded
	}
	return report
}

func (app application) unbindCaller(ctx context.Context, root home.Root) output.Report {
	// Native binding_command.rs:221.
	if failure := requireIndependentHost(ctx, ""); failure != nil {
		return failure
	}
	cli := newBindingCLI(app.store, app.caller.lookup)
	cli.requiredCaller = true
	// Native binding_command.rs run_with: unbind takes the caller's host
	// (caller_host with CallerNeed::Pane): the built-in member's pane, else
	// an approved external host's verified pane, before tmux.
	// A built-in member's own shell names the pty host (native
	// select_caller: TMT_PTY_PANE without tmux locators selects the pty
	// caller), whose supervisor proves the pane and clears the marker.
	member, failure := selectPTYCaller(ctx, root, cli.lookup)
	if failure != nil {
		return failure
	}
	if member != nil {
		return unbindPTYCaller(ctx, root, cli, app.store, member)
	}
	if approvals := host.ReadExternalApprovals(root); approvals.NamesExternalCaller(cli.lookup) {
		selected, failure := app.selectExternalFocus(ctx, approvals)
		if failure != nil {
			return failure
		}
		if caller := selected.Caller; caller != nil {
			return unbindExternalCaller(ctx, root, cli, app.store, caller)
		}
	}
	claim, failure := cli.callerClaim(ctx)
	if failure != nil {
		return failure
	}
	if cli.host == nil {
		return callerPaneMissing()
	}
	return withIdentityStore(ctx, root, app.store, identityOperationFailure(), func(store ports.Store) output.Report {
		cli.store = store
		return cli.unbind(ctx, claim)
	})
}

func (b bindingCLI) unbind(ctx context.Context, claim callerClaim) output.Report {
	pane := claim.pane
	unbound := bindingFailure("UNBOUND_PANE", "Pane has no active global name.", 1)
	// Native unbind proves the pane without initializing a server's TMT
	// identity (TestUnbindDetachesSavedAndRetiresTemporaryOnPrivateTmux).
	probe, err := b.host.ProbeBinding(ctx, pane)
	if err != nil {
		return callerPaneMissing()
	}
	if probe.State != core.EndpointProbeLive {
		// A newly opened server may have no Go metadata. Confirm the pane
		// without creating an ID or treating incomplete evidence as ownership.
		if !b.callerPaneExists(ctx, pane, claim) {
			return callerPaneMissing()
		}
		var recorded bool
		err := b.store.Read(ctx, func(tx ports.StoreTx) error {
			bindings, err := tx.Bindings().List()
			for _, binding := range bindings {
				if binding.Server.Socket == pane.Server && binding.PaneID == pane.PaneID {
					recorded = true
					break
				}
			}
			return err
		})
		if err != nil || recorded {
			return bindingUnverified()
		}
		return unbound
	}
	if !claim.matchesProbe(probe) || bindingPane(probe, pane) == nil {
		return callerPaneMissing()
	}
	return b.unbindProbed(ctx, pane, probe, b.clearMarker)
}

// unbindExternalCaller is native unbind on the caller's approved external
// host: that host observes the pane, and its driver clears the marker.
func unbindExternalCaller(ctx context.Context, root home.Root, cli bindingCLI, store ports.Store, caller *host.ExternalFocusCaller) output.Report {
	server, observed, err := observeExternalCaller(ctx, root, caller)
	if err != nil || observed == nil {
		return callerPaneMissing()
	}
	pane := ports.PaneRef{Server: server.Socket, PaneID: caller.PaneID}
	probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: server, Panes: []core.PaneObservation{*observed}}
	clear := func(ctx context.Context, binding core.Binding, identity core.Identity) (bool, error) {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		endpoint, err := host.ReadExternalApprovals(root).OpenAdoption(cleanup, process.Runner{}, binding.PaneID)
		if err != nil {
			return false, err
		}
		if endpoint == nil || endpoint.Name() != binding.Server.Host {
			return false, errExternalHostUnavailable
		}
		return endpoint.ClearBinding(cleanup, binding, identity)
	}
	return withIdentityStore(ctx, root, store, identityOperationFailure(), func(store ports.Store) output.Report {
		cli.store = store
		report := cli.unbindProbed(ctx, pane, probe, clear)
		if unbound, ok := report.(unbindReport); ok {
			// An external host has no tmux pane badge to end.
			unbound.badge = nil
			return unbound
		}
		return report
	})
}

// selectPTYCaller is the caller host selection for the binding commands
// that need the caller's pane (name, whoami, unbind): native select_caller
// gives a caller with TMT_PTY_PANE or TMT_PTY_SOCKET and no tmux locator the
// built-in host, whose supervisor authenticates this process as its
// program's descendant. It is nil when no such locator is set.
func selectPTYCaller(ctx context.Context, root home.Root, lookup func(string) (string, bool)) (*pty.MemberCallerEvidence, *output.Failure) {
	if !namesPTYCaller(lookup) {
		return nil, nil
	}
	id, _ := lookup("TMT_PTY_PANE")
	socket, _ := lookup("TMT_PTY_SOCKET")
	member, err := pty.ObserveMemberCaller(ctx, root, id, socket, os.Getpid())
	if errors.Is(err, pty.ErrShellUnreported) {
		return nil, olderTerminalShell()
	}
	if err != nil || member == nil || member.Relaunching {
		return nil, callerPaneMissing()
	}
	return member, nil
}

// namesPTYCaller reports whether the caller's locators select the built-in
// host: TMT_PTY_PANE or TMT_PTY_SOCKET, and no tmux locator.
func namesPTYCaller(lookup func(string) (string, bool)) bool {
	id, _ := lookup("TMT_PTY_PANE")
	socket, _ := lookup("TMT_PTY_SOCKET")
	tmuxSocket, _ := lookup("TMUX")
	tmuxPane, _ := lookup("TMUX_PANE")
	return (id != "" || socket != "") && tmuxSocket == "" && tmuxPane == ""
}

// ptyCallerProbe is the pty host's observation of the caller's own pane:
// its program and the marker its supervisor reports. An unmarked pane has
// no server identity to name and no binding.
func ptyCallerProbe(member pty.MemberCallerEvidence) (ports.PaneRef, core.EndpointProbe, *output.Failure) {
	pane := ports.PaneRef{Server: member.Socket, PaneID: member.PaneID}
	server := core.ServerEvidence{Host: "pty", Socket: member.Socket, PID: member.Supervisor.PID, StartTime: member.Supervisor.StartIdentity}
	observed := core.PaneObservation{ID: member.PaneID, PID: member.Program.PID, Incarnation: &member.Program.StartIdentity, Marker: member.Marker}
	if marker := member.Marker; marker != nil {
		if member.Shell {
			// A kept terminal's marker names the member's last program, which
			// has no live incarnation.
			observed.PID, observed.Incarnation, observed.Kept = marker.PanePID, nil, true
		}
		if marker.PanePID != observed.PID || !core.ValidUUID(marker.ServerID) {
			return pane, core.EndpointProbe{}, callerPaneMissing()
		}
		server.ID = marker.ServerID
	}
	return pane, core.EndpointProbe{State: core.EndpointProbeLive, Server: server, Panes: []core.PaneObservation{observed}}, nil
}

// unbindPTYCaller is native unbind on the pty host: the member's supervisor
// authenticates this process as its program's descendant and reports the
// pane's marker; the binding it names is detached or retired, then only that
// marker is cleared through the supervisor.
func unbindPTYCaller(ctx context.Context, root home.Root, cli bindingCLI, store ports.Store, member *pty.MemberCallerEvidence) output.Report {
	if member.Marker == nil {
		return bindingFailure("UNBOUND_PANE", "Pane has no active global name.", 1)
	}
	pane, probe, failure := ptyCallerProbe(*member)
	if failure != nil {
		return failure
	}
	clear := func(ctx context.Context, binding core.Binding, _ core.Identity) (bool, error) {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		return member.ClearBinding(cleanup, root, binding)
	}
	return withIdentityStore(ctx, root, store, identityOperationFailure(), func(store ports.Store) output.Report {
		cli.store = store
		report := cli.unbindProbed(ctx, pane, probe, clear)
		if unbound, ok := report.(unbindReport); ok {
			// The built-in host has no tmux pane badge to end.
			unbound.badge = nil
			return unbound
		}
		return report
	})
}

// unbindProbed detaches or retires the identity bound to the probed caller
// pane, then clears only that binding's marker through clear.
func (b bindingCLI) unbindProbed(ctx context.Context, pane ports.PaneRef, probe core.EndpointProbe,
	clear func(context.Context, core.Binding, core.Identity) (bool, error),
) output.Report {
	unbound := bindingFailure("UNBOUND_PANE", "Pane has no active global name.", 1)
	var entry bindingEntry
	key := core.EndpointKey{Host: probe.Server.Host, ServerID: probe.Server.ID, PaneID: pane.PaneID}
	err := b.store.Write(ctx, func(tx ports.StoreTx) error {
		var err error
		entry.binding, err = tx.Bindings().FindByEndpoint(key)
		if err != nil {
			return err
		}
		if entry.binding == nil {
			return unbound
		}
		entry.identity, err = tx.Identities().FindByID(entry.binding.IdentityID)
		if err != nil || entry.identity == nil {
			return requiredBindingLookup(err)
		}
		state, observed := core.EvaluateBinding(*entry.identity, entry.binding, probe)
		// The caller runs in the recorded pane, so it may also end a record
		// whose mark is foreign or gone. Clearing touches only its own mark.
		proved := state == core.BindingActive && observed != nil || state == core.BindingMarkerMismatch
		if !proved || entry.binding.PaneIncarnation == nil {
			return bindingUnverified()
		}
		var changed bool
		if entry.identity.Lifetime == core.LifetimeTemporary {
			changed, err = tx.Identities().Retire(*entry.identity, entry.binding, false, b.now())
		} else {
			changed, err = tx.Bindings().Detach(*entry.binding, b.now())
		}
		if err != nil || !changed {
			return requiredBindingLookup(err)
		}
		return nil
	})
	if err != nil {
		return bindingRejected(err)
	}
	// Compare and clear only the exact Go marker. A newer marker may have
	// appeared after the commit and belongs to the newer binding.
	if _, err := clear(ctx, *entry.binding, *entry.identity); markerClearCleanupFailed(err) {
		return bindingFailure("CLEANUP_ERROR", "Could not clean up command resources. Effects may already have occurred.", 1)
	}
	member := entry.identity
	return unbindReport{server: workspaceBindingServer(entry.binding),
		badge: &paneBadgeUpdate{binding: entry.binding, identity: *member, ended: true}, Unbound: true, ID: member.ID,
		Name: member.Name, Pane: pane.PaneID, Lifetime: member.Lifetime, Retired: member.Lifetime == core.LifetimeTemporary}
}

func requiredBindingLookup(err error) error {
	if err != nil {
		return err
	}
	return bindingUnverified()
}
