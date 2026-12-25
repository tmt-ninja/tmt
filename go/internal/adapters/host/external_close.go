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

// ExternalPaneCloses tells whether CloseExternalPane would ask the host to close
// the pane now. No means that a close ends nothing there.
func ExternalPaneCloses(ctx context.Context, root home.Root, runner ports.Process, identity core.Identity, binding core.Binding) (bool, error) {
	driver, _, err := closingDriver(ctx, root, runner, identity, binding)
	return driver != nil, err
}

// closingDriver is the driver that can close the member's pane, while the pane is
// still the verified shell that TMT opened. Without one it says what stays.
func closingDriver(ctx context.Context, root home.Root, runner ports.Process, identity core.Identity, binding core.Binding) (*externalDriver, ExternalPaneClose, error) {
	driver, err := externalBindingDriver(ctx, root, runner, binding, driverprotocol.OpSnapshot)
	if err != nil {
		return nil, ExternalPaneUnverified, err
	}
	if !driver.supports(driverprotocol.OpClose) {
		return nil, ExternalPaneUnsupported, nil
	}
	opened := false
	probe, err := driver.observeScopedPanes(ctx, binding.Server, []string{binding.PaneID}, nil, refuseUnsampled,
		func(pane driverprotocol.Pane) { opened = pane.OpenedByTMT })
	if err != nil {
		return nil, ExternalPaneUnverified, err
	}
	switch state, _ := core.EvaluateBinding(identity, &binding, probe); state {
	case core.BindingActive:
	case core.BindingEndpointLost:
		return nil, ExternalPaneGone, nil
	default:
		return nil, ExternalPaneUnverified, nil
	}
	if !opened {
		return nil, ExternalPaneForeign, nil
	}
	return driver, ExternalPaneUnverified, nil
}

// CloseExternalPane asks a member's host once to close its own pane, and only
// while the pane is still the verified shell that TMT opened. The caller has
// already stopped the agent and looked what else runs there.
func CloseExternalPane(ctx context.Context, root home.Root, runner ports.Process, identity core.Identity, binding core.Binding) (ExternalPaneClose, error) {
	driver, stays, err := closingDriver(ctx, root, runner, identity, binding)
	if driver == nil {
		return stays, err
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
