package cli

import (
	"context"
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
