package cli

import (
	"context"
	"errors"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// bindExternalCaller is native run_observed for a caller in an approved
// external host (Host::for_caller): the caller's pane, then a bind through
// the host's conditional publication. wait_for_launcher has no external
// arm. The caller's pane is observed once to fix what the bind must still
// find, exactly as a guarded add fixes its expected digest.
func (b bindingCLI) bindExternalCaller(ctx context.Context, root home.Root, caller *host.ExternalFocusCaller,
	selected bindingSelection,
) (bindingEntry, *output.Failure) {
	if caller == nil {
		return bindingEntry{}, launchCallerUnverified()
	}
	observe, cancel := context.WithTimeout(ctx, 2*time.Second)
	endpoint, err := host.ReadExternalApprovals(root).OpenAdoption(observe, process.Runner{}, caller.PaneID)
	var observed discoveryCandidate
	var failure *output.Failure
	switch {
	case err != nil:
		failure = guardedDriverFailure(err)
	case endpoint == nil:
		failure = launchCallerUnverified()
	default:
		observed, failure = observeGuardedExternal(observe, endpoint, caller.Server.Socket, caller.PaneID)
	}
	cancel()
	if failure != nil {
		return bindingEntry{}, failure
	}
	expect := discoveryDigest(observed.fence, caller.PaneID, discoveryDriver(observed.row.Display.Command))
	target, failure := b.guardedExternalCandidate(ctx, root, host.ReadExternalApprovals(root), caller.PaneID, caller.Server.Socket, expect)
	if failure != nil {
		return bindingEntry{}, failure
	}
	entry, _, _, failure := b.bindGuardedExternal(ctx, *target, selected, expect)
	return entry, failure
}

// externalForegroundProbe observes a binding on its approved external host
// for the launch, like the tmux and built-in arms of launchForeground.
func externalForegroundProbe(root home.Root, binding core.Binding) func(context.Context, ports.PaneRef) (core.EndpointProbe, error) {
	return func(ctx context.Context, _ ports.PaneRef) (core.EndpointProbe, error) {
		endpoint, err := host.ReadExternalApprovals(root).OpenAdoption(ctx, process.Runner{}, binding.PaneID)
		if err != nil {
			return core.EndpointProbe{}, err
		}
		if endpoint == nil || endpoint.Name() != binding.Server.Host {
			return core.EndpointProbe{}, errExternalHostUnavailable
		}
		return endpoint.ProbeBinding(ctx, binding)
	}
}

var errExternalHostUnavailable = errors.New("the binding's external host has no approved driver")

// observeExternalCaller observes the caller's pane on its approved external
// host once: the server evidence (its recorded ID when host_servers has it)
// and the pane's process and marker.
func observeExternalCaller(ctx context.Context, root home.Root, caller *host.ExternalFocusCaller) (core.ServerEvidence, *core.PaneObservation, error) {
	observe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	endpoint, err := host.ReadExternalApprovals(root).OpenAdoption(observe, process.Runner{}, caller.PaneID)
	if err != nil {
		return core.ServerEvidence{}, nil, err
	}
	if endpoint == nil || endpoint.Name() != caller.Server.Host {
		return core.ServerEvidence{}, nil, errExternalHostUnavailable
	}
	observed, failure := observeGuardedExternal(observe, endpoint, caller.Server.Socket, caller.PaneID)
	if failure != nil {
		return core.ServerEvidence{}, nil, errDestinationUnavailable
	}
	server := observed.fence.server
	page, err := storage.ReadExternalDiscovery(observe, root, server)
	if err != nil {
		return core.ServerEvidence{}, nil, err
	}
	if page.ServerID != nil {
		server.ID = *page.ServerID
	}
	process := observed.fence.process
	var incarnation *string
	if process.StartIdentity != "" {
		incarnation = &process.StartIdentity
	}
	return server, &core.PaneObservation{ID: caller.PaneID, PID: process.PID, Incarnation: incarnation,
		Marker: observed.fence.marker}, nil
}

// externalMoveTarget is the caller's pane on an approved external host as
// a move or switch destination (native move_session.rs through
// Host::for_caller): every probe observes it again; bind is the external
// caller bind that run uses.
func (b bindingCLI) externalMoveTarget(root home.Root, caller *host.ExternalFocusCaller) moveTarget {
	return moveTarget{socket: caller.Server.Socket, pane: caller.PaneID,
		probe: func(ctx context.Context) (core.ServerEvidence, *core.PaneObservation, error) {
			return observeExternalCaller(ctx, root, caller)
		},
		bind: func(ctx context.Context, selected bindingSelection) (bindingEntry, *output.Failure) {
			return b.bindExternalCaller(ctx, root, caller, selected)
		}}
}

// externalResumeDestination is resume's destination in the caller's
// external pane: verified re-elects the caller (native caller_pane after
// Host::for_caller) and requires the same pane on the same server socket.
func (app application) externalResumeDestination(root home.Root, bindings bindingCLI, caller *host.ExternalFocusCaller) resumeDestination {
	return resumeDestination{
		verified: func(ctx context.Context) bool {
			fresh, failure := app.launchCaller(ctx, root)
			return failure == nil && fresh != nil && fresh.PaneID == caller.PaneID && fresh.Server.Host == caller.Server.Host &&
				fresh.Server.Socket == caller.Server.Socket
		},
		bind: func(ctx context.Context, selected bindingSelection) (bindingEntry, *output.Failure) {
			return bindings.bindExternalCaller(ctx, root, caller, selected)
		},
	}
}

// externalCallerIdentity is native identity_context::optional for a resume
// with no name in an external pane: the identity bound to the caller's
// pane, or nil when the pane is unbound.
func externalCallerIdentity(ctx context.Context, root home.Root, caller *host.ExternalFocusCaller) (*string, *output.Failure) {
	server, _, err := observeExternalCaller(ctx, root, caller)
	if err != nil {
		return nil, launchCallerUnverified()
	}
	if server.ID == "" {
		return nil, nil
	}
	snapshot, err := storage.ReadCallerContext(ctx, root, core.EndpointKey{Host: server.Host, ServerID: server.ID, PaneID: caller.PaneID},
		uint64(wallClock{}.NowMs()))
	if err != nil {
		return nil, resumeStoreFailure()
	}
	if snapshot == nil {
		return nil, nil
	}
	name := string(snapshot.Identity.Name)
	return &name, nil
}
