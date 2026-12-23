package cli

import (
	"context"
	"math"
	"os"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// hookHostName names the approved external host that owns a hook's caller, ""
// for tmux or no host; false is doubt. A tmux pane that provably owns the
// caller asks no driver: a tmux server that was started in an external host's
// pane hands that host's variables to every pane it opens.
func (app application) hookHostName(ctx context.Context, approvals host.ExternalApprovals, runner ports.Process) (string, bool) {
	if !approvals.NamesExternalCaller(app.caller.lookup) || app.caller.onTmuxTerminal(ctx, runner) {
		return "", true
	}
	return approvals.HookCallerName(ctx, runner, os.Getpid(), app.caller.lookup)
}

// onTmuxTerminal reports whether the tmux pane that TMUX and TMUX_PANE name
// owns this process, with no other terminal between them
// (runtime.CallerOnPaneTerminal). False decides nothing.
func (c callerSelector) onTmuxTerminal(ctx context.Context, runner ports.Process) bool {
	if c.lookup == nil || c.discover == nil {
		return false
	}
	if c.tmuxOwned != nil && *c.tmuxOwned {
		return true
	}
	server, _ := c.lookup("TMUX")
	pane, _ := c.lookup("TMUX_PANE")
	claim, ok := parseCallerClaim(server, pane)
	if !ok {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	tmux, err := c.discover(ctx, claim.pane.Server, claim.serverPID, claim.pane.PaneID, os.Getpid())
	owned := err == nil && tmux.Pane == claim.pane && tmux.Process.PID <= math.MaxInt32 &&
		runtime.Observer{Process: runner}.CallerOnPaneTerminal(ctx, os.Getpid(),
			runtime.Incarnation{PID: int(tmux.Process.PID), Start: tmux.Process.StartIdentity})
	if c.tmuxOwned != nil {
		*c.tmuxOwned = owned
	}
	return owned
}

// observeExternalHookCaller is native host.rs for_verified_caller for a
// provider callback whose locators name the approved external host name
// (NamedHost::External, or Nested with tmux locators too): the callback's
// pinned ancestry, the driver's caller pane and its shell, the nearest
// ancestor between that shell and a nested tmux pane, then the recorded
// server and one probe of the pane. external is nil when the nested tmux
// pane is the nearer owner; its claim and probe are then tmux's.
func (app application) observeExternalHookCaller(ctx context.Context, root home.Root, approvals host.ExternalApprovals,
	name, tmuxSocket, tmuxPane string,
) (callerClaim, *host.ExternalHookCaller, core.EndpointProbe, *output.Failure) {
	refused := func() (callerClaim, *host.ExternalHookCaller, core.EndpointProbe, *output.Failure) {
		return callerClaim{}, nil, core.EndpointProbe{}, callerPaneMissing()
	}
	nested := tmuxSocket != "" || tmuxPane != ""
	var claim callerClaim
	if nested {
		var ok bool
		claim, ok = parseCallerClaim(tmuxSocket, tmuxPane)
		if !ok || app.caller.discover == nil || app.caller.probe == nil {
			return refused()
		}
	}
	discovery, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	observer := runtime.Observer{Process: app.caller.ancestry}
	chain, err := observer.PinnedCallerAncestry(discovery, os.Getpid())
	if err != nil {
		return refused()
	}
	caller, err := approvals.ReadHookCaller(discovery, app.caller.ancestry, name, app.caller.lookup)
	if err != nil {
		return refused()
	}
	var shell core.ProcessIncarnation
	if caller != nil {
		for _, link := range chain {
			if uint64(link.PID) == caller.ShellPID() {
				shell = core.ProcessIncarnation{PID: uint64(link.PID), StartIdentity: link.Start}
				break
			}
		}
	}
	if nested {
		var ok bool
		claim, ok = app.pinNestedAgyTmux(discovery, claim)
		if !ok {
			return refused()
		}
	}
	externalWins, depth, ok := nestedAgyPaneOwner(chain, shell, claim.process)
	if !ok || !recheckAgyAncestryPrefix(discovery, observer, chain[:depth+1]) {
		return refused()
	}
	if !externalWins {
		claim, probe, failure := app.probeNestedAgyTmux(ctx, claim)
		return claim, nil, probe, failure
	}
	server, err := caller.ResolveServer(ctx)
	if err != nil {
		return refused()
	}
	recorded, err := storage.ReadExternalDiscovery(ctx, root, server)
	if err != nil || recorded.ServerID == nil || !core.ValidUUID(*recorded.ServerID) {
		return refused()
	}
	server.ID = *recorded.ServerID
	probe, err := caller.ProbeBinding(ctx, server)
	if err != nil || ctx.Err() != nil || probe.State != core.EndpointProbeLive || probe.Server != server || len(probe.Panes) != 1 {
		return refused()
	}
	pane := probe.Panes[0]
	if pane.PID != shell.PID || pane.Incarnation == nil || *pane.Incarnation != shell.StartIdentity {
		return refused()
	}
	claim = callerClaim{pane: ports.PaneRef{Server: server.Socket, PaneID: pane.ID}}
	return claim, caller, probe, nil
}
