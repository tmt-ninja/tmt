package host

import (
	"context"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// ExternalPaneClose is what became of the pane of a stopped member.
type ExternalPaneClose int

const (
	// ExternalPaneUnverified left the pane open: nothing proved it was the
	// member's, or its host did not confirm the close.
	ExternalPaneUnverified ExternalPaneClose = iota
	// ExternalPaneUnsupported left it open: its host closes no panes.
	ExternalPaneUnsupported
	// ExternalPaneForeign left it open: TMT did not open it.
	ExternalPaneForeign
	ExternalPaneGone
	ExternalPaneClosed
)

// CloseExternalPane asks a member's host once to close its own pane, and only
// while the pane is still the verified shell that TMT opened. The caller has
// already stopped the agent.
func CloseExternalPane(ctx context.Context, root home.Root, runner ports.Process, identity core.Identity, binding core.Binding) (ExternalPaneClose, error) {
	driver, err := externalBindingDriver(ctx, root, runner, binding, driverprotocol.OpSnapshot)
	if err != nil {
		return ExternalPaneUnverified, err
	}
	if !driver.supports(driverprotocol.OpClose) {
		return ExternalPaneUnsupported, nil
	}
	opened := false
	probe, err := driver.observeScopedPanes(ctx, binding.Server, []string{binding.PaneID}, nil, refuseUnsampled,
		func(pane driverprotocol.Pane) { opened = pane.OpenedByTMT })
	if err != nil {
		return ExternalPaneUnverified, err
	}
	switch state, _ := core.EvaluateBinding(identity, &binding, probe); state {
	case core.BindingActive:
	case core.BindingEndpointLost:
		return ExternalPaneGone, nil
	default:
		return ExternalPaneUnverified, nil
	}
	if !opened {
		return ExternalPaneForeign, nil
	}
	err = driver.deliver(ctx, driverprotocol.OpClose, driverprotocol.CloseRequest{
		Socket: binding.Server.Socket, PaneID: binding.PaneID, PanePID: binding.PanePID,
	})
	var refusal *driverprotocol.DriverError
	switch {
	case err == nil:
		return ExternalPaneClosed, nil
	case !errors.Is(err, process.ErrChildCleanupUnconfirmed) && errors.As(err, &refusal) && refusal.Code == driverprotocol.ErrorNotFound:
		return ExternalPaneGone, nil
	}
	return ExternalPaneUnverified, err
}
