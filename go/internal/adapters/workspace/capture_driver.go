package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/config"
	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// DriverCaptureBudget bounds reading a host through its driver, which starts a
// program for each question.
const DriverCaptureBudget = time.Second

// CaptureDriverEvent saves one server of a host with a driver after a binding
// or a launch there changed. A host whose driver cannot read a layout is not
// saved, and nothing is created for it.
func CaptureDriverEvent(ctx context.Context, root home.Root, hostName, socket string, runner ports.Process) (bool, error) {
	return openDriverCapture(ctx, root, hostName, socket, nil, runner)
}

func openDriverCapture(ctx context.Context, root home.Root, hostName, socket string, hookAt *uint64, runner ports.Process) (bool, error) {
	enabled, err := config.WorkspaceCaptureEnabled(root)
	if err != nil || !enabled {
		return false, err
	}
	reader, err := host.OpenExternalLayout(ctx, root, runner, hostName)
	if errors.Is(err, host.ErrNoExternalLayout) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return captureDriver(ctx, root, hostName, socket, hookAt, reader.Read)
}

type readDriverLayout func(ctx context.Context, socket string) (*host.ExternalLayout, error)

// captureDriver coalesces a hook, which names its time, to one attempt for
// each period.
func captureDriver(ctx context.Context, root home.Root, hostName, socket string, hookAt *uint64, read readDriverLayout) (bool, error) {
	address := ServerAddress(hostName, socket)
	key := storeKey(address)
	if err := ensureWorkspaceStore(root, key); err != nil {
		return false, err
	}
	return captureRounds(ctx, root, key, hookAt == nil, func(ctx context.Context, store *publicationStore, due bool) (bool, error) {
		if hookAt != nil {
			if admitted, err := store.admitPeriod(*hookAt, due); err != nil || !admitted {
				return false, err
			}
		}
		previous, catalogue, err := store.previous(address)
		if err != nil {
			return false, err
		}
		ctx, cancel := context.WithTimeout(ctx, DriverCaptureBudget)
		defer cancel()
		found, err := read(ctx, socket)
		if err != nil {
			return false, err
		}
		if found == nil {
			return false, ErrCaptureServerNotCurrent
		}
		rows, err := storage.ReadWorkspaceSocket(ctx, root, socket)
		if err != nil {
			return false, err
		}
		snapshot := driverSnapshot(*found, rows)
		snapshot.standsForOpened(root, hostName, snapshot.Server.Process)
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if len(snapshot.Panes) == 0 {
			// A server that has just started, or one that lost everything: the
			// saved workspace stays as it is.
			return false, nil
		}
		return store.commitCapture(snapshot, previous, catalogue)
	})
}

// driverSnapshot writes what the driver reported as a saved workspace of the
// one format, on a grid, as the host names only shares of a window.
func driverSnapshot(found host.ExternalLayout, rows []storage.WorkspaceIdentity) Snapshot {
	snapshot := Snapshot{CapturedAtMs: uint64(max(0, time.Now().UnixMilli())), Server: SnapshotServer{
		Host: found.Server.Host, Socket: found.Server.Socket, ID: found.ID,
		Process: core.ProcessIncarnation{PID: found.Server.PID, StartIdentity: found.Server.StartTime}}}
	numbers := paneNumbers(found.Sessions)
	members := driverMembers(found, rows)
	add := func(session *SnapshotSession, id, name string, active bool, tree splitTree, focused string, zoomed bool) bool {
		layout, root, err := gridLayout(tree)
		if err != nil {
			return false
		}
		window := SnapshotWindow{ID: id, Name: name, Layout: layout, VisibleLayout: layout, Width: layoutGrid, Height: layoutGrid}
		for i, cell := range layoutLeaves(root) {
			native := numbers.names[cell.pane]
			pane := SnapshotPane{ID: savedPaneID(cell.pane), Native: native, Window: id, Index: uint64(i), Cwd: homeDirectory(), Identity: members[native]}
			if cwd := found.Panes[native].Cwd; cwd != nil {
				pane.Cwd = *cwd
			}
			if zoomed && native == focused {
				cell.left, cell.top, cell.width, cell.height = 0, 0, layoutGrid, layoutGrid
				window.VisibleLayout = layoutText(cell)
			}
			pane.Left, pane.Top, pane.Width, pane.Height = uint64(cell.left), uint64(cell.top), uint64(cell.width), uint64(cell.height)
			if i == 0 || native == focused {
				window.ActivePane = pane.ID
			}
			snapshot.Panes = append(snapshot.Panes, pane)
		}
		session.Windows = append(session.Windows, SnapshotLink{Index: uint64(len(session.Windows)), Window: id, Active: active})
		snapshot.Windows = append(snapshot.Windows, window)
		return true
	}
	for _, saved := range found.Sessions {
		session := SnapshotSession{ID: "$" + saved.ID, Name: saved.Name}
		// A pane outside the split tree opens in a window of its own.
		alone := func(pane, name string, active bool) {
			add(&session, "@"+pane, name, active, splitTree{pane: numbers.of[pane]}, pane, false)
		}
		for _, window := range saved.Windows {
			focused := ""
			if window.Focused != nil {
				focused = *window.Focused
			}
			if window.Root != nil && !add(&session, "@"+window.ID, window.Name, window.Active, numbers.tree(window.Root), focused, window.Zoomed) {
				for i, pane := range window.Root.Panes() {
					alone(pane, window.Name, window.Active && i == 0)
				}
			}
			for i, pane := range window.Floating {
				alone(pane, window.Name, window.Active && window.Root == nil && i == 0)
			}
		}
		for _, pane := range saved.Detached {
			alone(pane, "", false)
		}
		if len(session.Windows) == 0 {
			continue
		}
		if !slices.ContainsFunc(session.Windows, func(link SnapshotLink) bool { return link.Active }) {
			session.Windows[0].Active = true
		}
		snapshot.Sessions = append(snapshot.Sessions, session)
	}
	return snapshot
}

// driverMembers finds the member of each pane. The record decides: the same
// run of the server, the same pane and the same first process. A mark that does
// not agree makes the member unverified, unless it is another member's.
func driverMembers(found host.ExternalLayout, rows []storage.WorkspaceIdentity) map[string]*SnapshotIdentity {
	bindings := make(map[core.BindingID]bool, len(rows))
	for _, row := range rows {
		if row.Binding != nil {
			bindings[row.Binding.ID] = true
		}
	}
	members := make(map[string]*SnapshotIdentity)
	for _, row := range rows {
		binding := row.Binding
		if binding == nil || binding.IdentityID != row.Identity.ID || !sameDriverServer(binding.Server, found.Server) {
			continue
		}
		pane, exists := found.Panes[binding.PaneID]
		if !exists || pane.PID != binding.PanePID || core.IncarnationsDiffer(binding.PaneIncarnation, pane.Incarnation) {
			continue
		}
		identity := snapshotRecordedIdentity(row)
		if !binding.OwnsMarker(row.Identity.ID, pane.Marker) {
			if pane.Marker != nil && pane.Marker.BindingID != binding.ID && bindings[pane.Marker.BindingID] {
				continue
			}
			reason := "pane_marker"
			identity.Unverified = &reason
		}
		members[binding.PaneID] = &identity
	}
	return members
}

func sameDriverServer(a, b core.ServerEvidence) bool {
	return a.Host == b.Host && a.Socket == b.Socket && a.PID == b.PID && a.StartTime == b.StartTime
}

// numberedPanes gives each pane ID of a driver a number, as a saved layout
// names its panes by numbers.
type numberedPanes struct {
	of    map[string]uint32
	names map[uint32]string
}

// paneNumbers derives the number from the ID, so that a pane keeps it in every
// save of its server.
func paneNumbers(sessions []driverprotocol.LayoutSession) numberedPanes {
	var ids []string
	for _, session := range sessions {
		for _, window := range session.Windows {
			if window.Root != nil {
				ids = append(ids, window.Root.Panes()...)
			}
			ids = append(ids, window.Floating...)
		}
		ids = append(ids, session.Detached...)
	}
	slices.SortFunc(ids, strings.Compare)
	numbers := numberedPanes{make(map[string]uint32, len(ids)), make(map[uint32]string, len(ids))}
	for _, id := range ids {
		sum := sha256.Sum256([]byte(id))
		number := binary.BigEndian.Uint32(sum[:4])
		for numbers.names[number] != "" {
			number++
		}
		numbers.of[id], numbers.names[number] = number, id
	}
	return numbers
}

func (n numberedPanes) tree(cell *driverprotocol.LayoutCell) splitTree {
	if cell.Split == "" {
		return splitTree{pane: n.of[cell.Pane]}
	}
	first, second := n.tree(cell.First), n.tree(cell.Second)
	return splitTree{columns: cell.Split == driverprotocol.LayoutColumns, ratio: cell.Ratio, first: &first, second: &second}
}
