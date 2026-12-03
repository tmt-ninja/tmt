package cli

import (
	"context"
	"errors"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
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
	target, failure := b.guardedExternalCandidate(ctx, root, caller.PaneID, caller.Server.Socket, expect)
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
