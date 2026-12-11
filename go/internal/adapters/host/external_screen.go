//go:build darwin || linux

package host

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// ExternalPaneScreen admits one read from the registered host's exact pane.
func ExternalPaneScreen(ctx context.Context, root home.Root, runner ports.Process,
	identity core.Identity, binding core.Binding,
) (core.BindingEvidence, string, error) {
	driver, evidence, err := prepareExternalScreen(ctx, root, runner, identity, binding)
	if err != nil || evidence != core.BindingActive {
		return evidence, "", err
	}
	reply, err := callExternalDriver[driverprotocol.CaptureRequest, driverprotocol.CaptureResponse](
		ctx, driver, driverprotocol.CaptureRequest{Socket: binding.Server.Socket, PaneID: binding.PaneID, Lines: 0})
	return evidence, reply.Text, err
}

func prepareExternalScreen(ctx context.Context, root home.Root, runner ports.Process,
	identity core.Identity, binding core.Binding,
) (*externalDriver, core.BindingEvidence, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	server := binding.Server
	if !validFocusServer(server) {
		return nil, core.BindingUnknown, ErrDriverUnavailable
	}
	driver, _, err := externalDriverFor(ctx, root, runner, server.Host)
	if err != nil {
		return nil, core.BindingUnknown, err
	}
	if driver == nil || !driver.supports(driverprotocol.OpSnapshot) || !driver.grammar.IsPaneID(binding.PaneID) {
		return nil, core.BindingUnknown, ErrDriverUnavailable
	}
	panes := []string{binding.PaneID}
	answer, snapshotErr := callExternalDriver[driverprotocol.SnapshotRequest, driverprotocol.SnapshotResponse](
		ctx, driver, driverprotocol.SnapshotRequest{Socket: server.Socket, Panes: &panes})
	if snapshotErr != nil {
		var refusal *driverprotocol.DriverError
		if !errors.As(snapshotErr, &refusal) ||
			refusal.Code != driverprotocol.ErrorUnavailable && refusal.Code != driverprotocol.ErrorNotFound {
			return nil, core.BindingUnknown, snapshotErr
		}
	}
	if !answer.Within(&panes) {
		return nil, core.BindingUnknown, ErrDriverUnavailable
	}
	pids := []int{int(server.PID)}
	for _, pane := range answer.Panes {
		pids = append(pids, int(pane.PanePID))
	}
	observer := runtime.Observer{Process: runner}
	starts, err := observer.ObserveStarts(ctx, pids)
	if err != nil {
		return nil, core.BindingUnknown, err
	}
	seen := starts[int(server.PID)]
	if !seen.Valid() {
		observed, err := observer.Observe(ctx, int(server.PID))
		if err == nil && ctx.Err() == nil && observed.State == runtime.Gone {
			return nil, core.BindingEndpointLost, nil
		}
		return nil, core.BindingUnknown, err
	}
	if ctx.Err() != nil {
		return nil, core.BindingUnknown, ctx.Err()
	}
	if seen.Start != server.StartTime {
		return nil, core.BindingEndpointLost, nil
	}
	if snapshotErr != nil {
		return nil, core.BindingUnknown, snapshotErr
	}
	probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: server}
	for _, pane := range answer.Panes {
		start := starts[int(pane.PanePID)]
		var incarnation *string
		if start.Valid() {
			incarnation = &start.Start
		}
		probe.Panes = append(probe.Panes, core.PaneObservation{ID: pane.ID, PID: pane.PanePID,
			Incarnation: incarnation, Marker: externalMarker(pane.Marker)})
	}
	evidence, _ := core.EvaluateBinding(identity, &binding, probe)
	return driver, evidence, nil
}

// CaptureExternalPane is native Host::capture on an external host
// (host/external/session.rs capture :923-945): the last lines of an explicit
// pane through the approved driver's `capture`, within the op's own
// deadline. Native asks nothing of the driver's capabilities here: a host
// with no approved driver is ErrDriverUnavailable (HostError::Unavailable),
// and any approved driver is called, so one that declares no capture op
// answers for itself (its refusal is a DriverRefused DriverFailure, its
// failed run a process one). Go only: a pane ID outside the driver's
// declared syntax is refused before the call.
func CaptureExternalPane(ctx context.Context, root home.Root, runner ports.Process, server core.ServerEvidence,
	paneID string, lines uint64,
) (string, error) {
	driver, _, err := externalDriverFor(ctx, root, runner, server.Host)
	if err != nil {
		return "", err
	}
	if driver == nil || !driver.grammar.IsPaneID(paneID) {
		return "", ErrDriverUnavailable
	}
	reply, err := callExternalDriver[driverprotocol.CaptureRequest, driverprotocol.CaptureResponse](
		ctx, driver, driverprotocol.CaptureRequest{Socket: server.Socket, PaneID: paneID, Lines: uint32(min(lines, math.MaxUint32))})
	return reply.Text, err
}
