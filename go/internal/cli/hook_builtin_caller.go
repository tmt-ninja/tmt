package cli

import (
	"context"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// observeBuiltinHookCaller is the built-in half of native
// host/external/caller.rs: when TMT_PTY_PANE or TMT_PTY_SOCKET is set, a
// provider callback's caller is the built-in member (host::pty::caller),
// authenticated through its supervisor and the callback's ancestry before its
// marker is trusted. A failed PTY claim grants no tmux fallback. builtin is
// false when neither is set; the callback then observes tmux exactly as before.
func (app application) observeBuiltinHookCaller(ctx context.Context, root home.Root) (claim callerClaim, probe core.EndpointProbe,
	failure *output.Failure, builtin bool,
) {
	if app.caller.lookup == nil {
		return callerClaim{}, core.EndpointProbe{}, nil, false
	}
	id, _ := app.caller.lookup("TMT_PTY_PANE")
	socket, _ := app.caller.lookup("TMT_PTY_SOCKET")
	if id == "" && socket == "" {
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
