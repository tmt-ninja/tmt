package host

import (
	"context"
	"errors"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// ExternalLayout is everything one server of a host with a driver holds.
type ExternalLayout struct {
	Server core.ServerEvidence
	// ID is the promise that pane IDs outlive a restart of the server.
	ID       *string
	Sessions []driverprotocol.LayoutSession
	// Panes are the panes that run a program now.
	Panes map[string]ExternalLayoutPane
}

type ExternalLayoutPane struct {
	core.PaneObservation
	Cwd     *string
	Command string
}

// ErrNoExternalLayout says that this host has no approved driver that can read
// a layout.
var ErrNoExternalLayout = errors.New("the driver of this host cannot read a layout")

// ExternalLayoutReader reads the servers of one host. It changes nothing.
type ExternalLayoutReader struct{ driver *externalDriver }

func OpenExternalLayout(ctx context.Context, root home.Root, runner ports.Process, name string) (ExternalLayoutReader, error) {
	driver, _, err := externalDriverFor(ctx, root, runner, name)
	if err != nil {
		return ExternalLayoutReader{}, err
	}
	if driver == nil || !driver.supports(driverprotocol.OpLayout) || !driver.supports(driverprotocol.OpServer) || !driver.supports(driverprotocol.OpSnapshot) {
		return ExternalLayoutReader{}, ErrNoExternalLayout
	}
	return ExternalLayoutReader{driver}, nil
}

// Read answers nil when no server runs on the socket.
func (r ExternalLayoutReader) Read(ctx context.Context, socket string) (*ExternalLayout, error) {
	server, err := callExternalDriver[driverprotocol.ServerRequest, driverprotocol.ServerResponse](ctx, r.driver, driverprotocol.ServerRequest{Socket: &socket})
	if err != nil || server.Server == nil {
		return nil, err
	}
	if server.Server.Socket != socket {
		return nil, errors.New("the driver answered for another socket")
	}
	arranged, err := callExternalDriver[driverprotocol.LayoutRequest, driverprotocol.LayoutResponse](ctx, r.driver, driverprotocol.LayoutRequest{Socket: socket})
	if err != nil {
		return nil, err
	}
	snapshot, err := callExternalDriver[driverprotocol.SnapshotRequest, driverprotocol.SnapshotResponse](ctx, r.driver, driverprotocol.SnapshotRequest{Socket: socket})
	if err != nil {
		return nil, err
	}
	pids := []int{int(server.Server.PID)}
	for _, pane := range snapshot.Panes {
		pids = append(pids, int(pane.PanePID))
	}
	slices.Sort(pids)
	starts := make(map[int]runtime.Incarnation, len(pids))
	for batch := range slices.Chunk(slices.Compact(pids), 257) {
		observed, err := (runtime.Observer{Process: r.driver.runner}).ObserveStarts(ctx, batch)
		if err != nil {
			return nil, err
		}
		for pid, start := range observed {
			starts[pid] = start
		}
	}
	start := starts[int(server.Server.PID)]
	if !start.Valid() {
		return nil, errors.New("the server of this host is gone")
	}
	found := &ExternalLayout{ID: arranged.ServerID, Sessions: arranged.Sessions, Panes: make(map[string]ExternalLayoutPane, len(snapshot.Panes)),
		Server: core.ServerEvidence{Host: r.driver.record.Name, Socket: socket, PID: server.Server.PID, StartTime: start.Start}}
	for _, pane := range snapshot.Panes {
		row := ExternalLayoutPane{core.PaneObservation{ID: pane.ID, PID: pane.PanePID, Marker: externalMarker(pane.Marker)}, pane.Cwd, pane.Command}
		if start := starts[int(pane.PanePID)]; start.Valid() {
			row.Incarnation = &start.Start
		}
		found.Panes[pane.ID] = row
	}
	return found, nil
}
