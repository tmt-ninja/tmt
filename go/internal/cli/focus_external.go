//go:build darwin || linux

package cli

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func (app application) externalFocusSelection(ctx context.Context, root home.Root) (host.ExternalFocusSelection, *output.Failure) {
	return app.selectExternalFocus(ctx, host.ReadExternalApprovals(root))
}

func (app application) selectExternalFocus(ctx context.Context, approvals host.ExternalApprovals) (host.ExternalFocusSelection, *output.Failure) {
	return app.selectExternalCaller(ctx, approvals, time.Second)
}

func (app application) selectExternalCaller(ctx context.Context, approvals host.ExternalApprovals, budget time.Duration) (host.ExternalFocusSelection, *output.Failure) {
	lookup := app.caller.lookup
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	if approvals.NamesExternalCaller(lookup) && app.caller.onTmuxTerminal(ctx, process.Runner{}) {
		return host.ExternalFocusSelection{Targets: approvals.Targets()}, nil
	}
	selection, err := approvals.SelectFocus(ctx, process.Runner{}, os.Getpid(), lookup, nil)
	if err != nil {
		return selection, hostSelectionFailure(err)
	}
	if selection.Caller == nil || app.caller.discover == nil {
		return selection, nil
	}
	tmuxEnv, _ := lookup("TMUX")
	pane, _ := lookup("TMUX_PANE")
	if tmuxEnv == "" && pane == "" {
		return selection, nil
	}
	socket, pid, _, valid := parseTmuxClaim(tmuxEnv)
	if tmuxEnv != "" && !valid || pane != "" && !validCallerPane(pane) || pid > math.MaxInt32 {
		return selection, nil
	}
	snapshot, err := app.caller.discover(ctx, socket, pid, pane, os.Getpid())
	if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
		return selection, hostSelectionFailure(err)
	}
	if ctx.Err() != nil || err == nil && selection.TmuxOwnsCaller(snapshot.Process) {
		selection.Caller = nil
	}
	return selection, nil
}

func focusExternalTarget(ctx context.Context, root home.Root, selected host.ExternalFocusSelection, selector string,
	entry bindingEntry, direct bool, lookup func(string) (string, bool),
) output.Report {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if !direct {
		if entry.identity == nil {
			return identityMissing(selector)
		}
		if entry.binding == nil {
			return focusInactive(selector)
		}
		return focusExternalBinding(ctx, root, selected.Caller, entry, lookup)
	}

	text := core.TargetText(selector)
	if (core.HostTargets{}).IsPaneTarget(text) {
		return focusHostUnsupported(false)
	}
	caller := selected.Caller
	runner := process.Runner{}
	paneID := text
	if exactHost, exact := selected.Targets.PaneIDHost(text); exact {
		if exactHost != caller.Server.Host {
			return focusHostUnsupported(false)
		}
	} else {
		var err error
		paneID, err = host.ResolveExternalFocusTarget(ctx, root, runner, caller, text)
		if err != nil {
			return externalFocusDriverFailure(err)
		}
		if paneID == "" {
			return bindingPaneMissing(selector)
		}
	}
	observation, err := host.DiscoverExternal(ctx, root, runner, caller.Server.Host, caller.Server.Socket, paneID)
	if err != nil {
		return externalFocusDriverFailure(err)
	}
	if observation.Source != "ok" || observation.Truncated || observation.Socket != caller.Server.Socket ||
		observation.Server.PID != caller.Server.PID || observation.Server.StartIdentity != caller.Server.StartTime {
		return focusChanged()
	}
	if len(observation.Candidates) == 0 {
		return bindingPaneMissing(selector)
	}
	target := observation.Candidates[0]
	if len(observation.Candidates) != 1 || target.ID != paneID || target.Reason != "" {
		return focusChanged()
	}
	page, err := storage.ReadExternalDiscovery(ctx, root, caller.Server)
	if err != nil || page.Truncated {
		return focusStoreFailure()
	}
	var owner *storage.DiscoveryEntry
	for _, row := range page.Entries {
		if row.Binding.PaneID == target.ID {
			if owner != nil {
				return focusChanged()
			}
			owner = &row
		}
	}
	if owner != nil {
		if page.ServerID == nil || owner.Binding.Server.ID != *page.ServerID || target.Marker == nil ||
			owner.Binding.PanePID != target.Process.PID || owner.Binding.PaneIncarnation == nil ||
			*owner.Binding.PaneIncarnation != target.Process.StartIdentity {
			return focusChanged()
		}
		return focusExternalBinding(ctx, root, caller, bindingEntry{identity: &owner.Identity, binding: &owner.Binding}, lookup)
	}
	if target.Marker != nil {
		return focusChanged()
	}
	focused, err := host.FocusExternalPane(ctx, root, runner, caller, caller.Server, target.ID, target.Process)
	return externalFocusReport(focused, err)
}

func focusExternalBinding(ctx context.Context, root home.Root, selected *host.ExternalFocusCaller,
	entry bindingEntry, lookup func(string) (string, bool),
) output.Report {
	server := entry.binding.Server
	observed := server
	observed.ID = ""
	if selected.Server != observed {
		return focusHostUnsupported(false)
	}
	runner := process.Runner{}
	caller, err := host.ObserveExternalFocusCaller(ctx, root, runner, server, os.Getpid(), lookup)
	if err != nil {
		return externalFocusFailure(err)
	}
	if caller.PaneID != selected.PaneID || caller.Viewer != selected.Viewer {
		return focusHostUnsupported(false)
	}
	focused, err := host.FocusExternal(ctx, root, runner, caller, *entry.identity, *entry.binding)
	return externalFocusReport(focused, err)
}

func externalFocusReport(focused host.ExternalFocus, err error) output.Report {
	if err != nil {
		return externalFocusDriverFailure(err)
	}
	return focusPaneReport(focused.Interface, focused.Previous, focused.Viewer)
}

// hostSelectionFailure is the failure of choosing the caller's host: native
// caller_context.rs selection_failed (:66-73) for a read that could not
// clean up, whose sentence every command that selects the caller's host
// shares. Any other failure of the selection keeps its own document.
func hostSelectionFailure(err error) *output.Failure {
	if slow := (*host.CallerSlow)(nil); errors.As(err, &slow) {
		return callerSlow(slow)
	}
	if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
		return bindingFailure("CLEANUP_ERROR", "Could not tell which host this command runs in: a process started to look for the caller's pane could not be stopped. Nothing was changed; run the command again.", 1)
	}
	return externalFocusFailure(err)
}

// callerSlow is a start that does not know its pane, as its host was too slow.
func callerSlow(slow *host.CallerSlow) *output.Failure {
	failure := bindingFailure("PANE_NOT_FOUND", fmt.Sprintf(
		"%s did not answer within %d s which pane this is, so no agent was launched.", slow.Driver, int(host.RequiredCallerBudget.Seconds())), 3)
	words := []string{flavor.Binary}
	for _, word := range os.Args[1:] {
		words = append(words, core.CommandWord(word))
	}
	failure.Suggestion = "When the computer is less busy, run again: " + strings.Join(words, " ")
	return failure
}

// externalFocusDriverFailure is native endpoint_failure for a driver call of
// the focus itself: the HostError's own Display as RECONCILIATION_FAILED,
// its failed cleanup said in it. The identity route's focus returns it as
// ActionError::Evidence (host/external/session.rs focus :805-807); the pane
// route maps resolve_servers and focus_external_pane with endpoint_failure
// and pane_presence through binding_failure's Endpoint arm (target.rs
// :54-55, focus_command.rs :176-180). A host that cannot focus is asked
// first.
func externalFocusDriverFailure(err error) *output.Failure {
	var driver *host.DriverFailure
	if !errors.Is(err, host.ErrExternalFocusUnsupported) && errors.As(err, &driver) && driver.HostText() != "" {
		return bindingFailure("RECONCILIATION_FAILED", driver.HostText(), 1)
	}
	return externalFocusFailure(err)
}

func externalFocusFailure(err error) *output.Failure {
	switch {
	case errors.Is(err, process.ErrChildCleanupUnconfirmed):
		return bindingFailure("CLEANUP_ERROR", "Could not clean up the host driver. Inspect it before retrying.", 1)
	case errors.Is(err, host.ErrExternalFocusUnsupported):
		return focusHostUnsupported(false)
	default:
		return focusChanged()
	}
}

// observeImplicitCaller is native caller_context::host (Host::for_caller
// with the approved drivers, host.rs for_caller_with_drivers and
// nested.rs nearest_nested_external) for identity_context's implicit
// caller: when an approved external host's locator is set, the nearest
// verified pane wins and is observed through that host, as whoami does;
// doubt, or a nearer tmux pane, keeps tmux (handled false). A selection
// read that fails to clean up is an error.
func (app application) observeImplicitCaller(root home.Root) func(context.Context) (callerClaim, core.EndpointProbe, *output.Failure, bool) {
	return composeImplicitCaller(app.selectImplicitCaller(root))
}

// composeImplicitCaller is the choice and the observation in one call.
func composeImplicitCaller(choice func(context.Context) (callerObservation, *output.Failure)) callerObservation {
	return func(ctx context.Context) (callerClaim, core.EndpointProbe, *output.Failure, bool) {
		observe, failure := choice(ctx)
		if failure != nil {
			return callerClaim{}, core.EndpointProbe{}, failure, true
		}
		return observe(ctx)
	}
}

// selectImplicitCaller is the choice alone, native caller_context::host:
// which host the implicit caller runs in. Its one failure is a selection
// read that could not be stopped. The function it returns observes the
// caller in the host chosen here and selects nothing again, so a command
// that takes the host first and observes the caller later (talk,
// preparation.rs :21-25 and :145) reads the driver once. The built-in host
// comes first, as for the binding commands (selectPTYCaller): a member's
// talk, x or inbox is its own, not an anonymous caller's.
func (app application) selectImplicitCaller(root home.Root) func(context.Context) (callerObservation, *output.Failure) {
	external := app.selectExternalImplicitCaller(root)
	return func(ctx context.Context) (callerObservation, *output.Failure) {
		if app.caller.lookup == nil || !namesPTYCaller(app.caller.lookup) {
			return external(ctx)
		}
		lookup := app.caller.lookup
		return func(ctx context.Context) (callerClaim, core.EndpointProbe, *output.Failure, bool) {
			member, failure := selectPTYCaller(ctx, root, lookup)
			if failure != nil {
				return callerClaim{}, core.EndpointProbe{}, failure, true
			}
			if member.Shell {
				// No agent runs there that this command could act for.
				return callerClaim{}, core.EndpointProbe{}, callerPaneMissing(), true
			}
			pane, probe, failure := ptyCallerProbe(*member)
			if failure != nil {
				return callerClaim{}, core.EndpointProbe{}, failure, true
			}
			return callerClaim{pane: pane}, probe, nil, true
		}, nil
	}
}

// selectExternalImplicitCaller chooses an approved external host the
// caller's locators name; no Caller leaves the observation to tmux.
func (app application) selectExternalImplicitCaller(root home.Root) func(context.Context) (callerObservation, *output.Failure) {
	choose := func(ctx context.Context) (host.ExternalFocusSelection, *output.Failure) {
		if app.caller.lookup == nil {
			return host.ExternalFocusSelection{}, nil
		}
		approvals := host.ReadExternalApprovals(root)
		if !approvals.NamesExternalCaller(app.caller.lookup) {
			return host.ExternalFocusSelection{}, nil
		}
		return app.selectExternalFocus(ctx, approvals)
	}
	observe := func(ctx context.Context, selection host.ExternalFocusSelection) (callerClaim, core.EndpointProbe, *output.Failure, bool) {
		// Native selected(Selector::Pane): resolve_servers, then
		// pane_presence through the host's scoped snapshot. An unresolved
		// server or an unobservable pane has no identity (anonymous for an
		// optional selection); only an unconfirmed cleanup is an error.
		server := selection.Caller.Server
		page, err := storage.ReadExternalDiscovery(ctx, root, server)
		if err != nil {
			return callerClaim{}, core.EndpointProbe{}, callerPaneMissing(), true
		}
		if page.ServerID != nil {
			server.ID = *page.ServerID
		}
		claim := callerClaim{pane: ports.PaneRef{Server: server.Socket, PaneID: selection.Caller.PaneID}}
		probe, _, err := host.ProbeExternalServer(ctx, root, process.Runner{}, server, []string{selection.Caller.PaneID})
		if err != nil {
			// Native pane_presence through binding_failure's Endpoint arm
			// (identity_context.rs selected :176-183): the driver's own text.
			return callerClaim{}, core.EndpointProbe{}, externalFocusDriverFailure(err), true
		}
		if server.ID == "" {
			probe = core.EndpointProbe{}
		}
		return claim, probe, nil, true
	}
	return splitImplicitCaller(choose, observe)
}

// splitImplicitCaller joins the two halves. choose answers which external
// host the caller runs in: no Caller when tmux owns it or no locator names
// one. observe reads the caller in that host. choose runs once per call of
// the returned function and never from the observation it returns.
func splitImplicitCaller(
	choose func(context.Context) (host.ExternalFocusSelection, *output.Failure),
	observe func(context.Context, host.ExternalFocusSelection) (callerClaim, core.EndpointProbe, *output.Failure, bool),
) func(context.Context) (callerObservation, *output.Failure) {
	return func(ctx context.Context) (callerObservation, *output.Failure) {
		selection, failure := choose(ctx)
		switch {
		case failure != nil && failure.Code == "CLEANUP_ERROR":
			return nil, failure
		case failure != nil:
			return func(context.Context) (callerClaim, core.EndpointProbe, *output.Failure, bool) {
				return callerClaim{}, core.EndpointProbe{}, failure, true
			}, nil
		case selection.Caller == nil:
			return func(context.Context) (callerClaim, core.EndpointProbe, *output.Failure, bool) {
				return callerClaim{}, core.EndpointProbe{}, nil, false
			}, nil
		}
		return func(ctx context.Context) (callerClaim, core.EndpointProbe, *output.Failure, bool) {
			return observe(ctx, selection)
		}, nil
	}
}
