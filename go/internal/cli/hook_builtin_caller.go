package cli

import (
	"context"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// observeVerifiedHookCaller is native host.rs for_verified_caller for a
// provider callback, by environment.named_host. When TMT_PTY_PANE or
// TMT_PTY_SOCKET is set the caller is the built-in member (host::pty::caller),
// authenticated through its supervisor and the callback's ancestry before its
// marker is trusted; a locator of an approved external host as well is
// ambiguous. When only an approved external host's locator is set, the
// caller is that host's pane, or the nested tmux pane when it is nearer
// (observeExternalHookCaller). A failed claim grants no tmux fallback.
// handled is false when no such locator is set; the callback then observes
// tmux exactly as before.
func (app application) observeVerifiedHookCaller(ctx context.Context, root home.Root) (claim callerClaim, probe core.EndpointProbe,
	failure *output.Failure, handled bool,
) {
	if app.caller.lookup == nil {
		return callerClaim{}, core.EndpointProbe{}, nil, false
	}
	id, _ := app.caller.lookup("TMT_PTY_PANE")
	socket, _ := app.caller.lookup("TMT_PTY_SOCKET")
	approvals := host.ReadExternalApprovals(root)
	name, unambiguous := approvals.HookCallerName(ctx, app.caller.ancestry, os.Getpid(), app.caller.lookup)
	switch {
	case !unambiguous || name != "" && (id != "" || socket != ""):
		return callerClaim{}, core.EndpointProbe{}, callerPaneMissing(), true
	case name != "":
		tmuxSocket, _ := app.caller.lookup("TMUX")
		tmuxPane, _ := app.caller.lookup("TMUX_PANE")
		claim, _, probe, failure := app.observeExternalHookCaller(ctx, root, approvals, name, tmuxSocket, tmuxPane)
		return claim, probe, failure, true
	case id == "" && socket == "":
		return callerClaim{}, core.EndpointProbe{}, nil, false
	}
	member, err := pty.ObserveMemberCaller(ctx, root, id, socket, os.Getpid())
	if err != nil || member == nil || member.Marker == nil || member.Relaunching ||
		member.Marker.PanePID != member.Program.PID || !core.ValidUUID(member.Marker.ServerID) {
		return callerClaim{}, core.EndpointProbe{}, callerPaneMissing(), true
	}
	server := core.ServerEvidence{Host: "pty", ID: member.Marker.ServerID, Socket: member.Socket,
		PID: member.Supervisor.PID, StartTime: member.Supervisor.StartIdentity}
	claim = callerClaim{pane: ports.PaneRef{Server: member.Socket, PaneID: member.PaneID}}
	probe = core.EndpointProbe{State: core.EndpointProbeLive, Server: server, Panes: []core.PaneObservation{{
		ID: member.PaneID, PID: member.Program.PID, Incarnation: &member.Program.StartIdentity, Marker: member.Marker,
	}}}
	return claim, probe, nil, true
}
