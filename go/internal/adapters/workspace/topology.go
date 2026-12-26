package workspace

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

var errWorkspaceTopology = errors.New("Inconsistent tmux workspace topology.")

// ObserveSnapshot rechecks the recorded server before querying its socket,
// then binds the observed topology and optional identity data to native starts.
func ObserveSnapshot(ctx context.Context, root home.Root, previous SnapshotServer, client tmux.Client) (Snapshot, error) {
	return observeSnapshot(ctx, root, previous, nil, client)
}

func observeSnapshot(ctx context.Context, root home.Root, previous SnapshotServer, bound *core.ServerEvidence, client tmux.Client) (Snapshot, error) {
	if previous.Process.PID == 0 || previous.Process.PID > math.MaxInt32 {
		return Snapshot{}, ErrCaptureServerNotCurrent
	}
	process := runtime.Observer{Process: client.Process}
	recordedPID := int(previous.Process.PID)
	before, err := process.ObserveStarts(ctx, []int{recordedPID})
	start := before[recordedPID]
	if err != nil || !start.Valid() || bound == nil && start.Start != previous.Process.StartIdentity {
		return Snapshot{}, ErrCaptureServerNotCurrent
	}
	// A binding records tmux's server start time. The workspace document
	// records the OS process start, which is observed across the query.
	if bound != nil {
		previous.Process.StartIdentity = start.Start
	}
	topology, err := client.WorkspaceTopology(ctx, previous.Socket)
	if err != nil {
		return Snapshot{}, err
	}
	if topology.Server.PID != previous.Process.PID || bound != nil && topology.Server != *bound {
		return Snapshot{}, ErrCaptureServerChanged
	}
	return observeTopologySnapshot(ctx, root, topology, process, &previous, nil)
}

type workspaceCaller struct {
	pane string
	pid  int
}

func observeTopologySnapshot(ctx context.Context, root home.Root, topology tmux.WorkspaceTopology, process runtime.Observer, expected *SnapshotServer, caller *workspaceCaller) (Snapshot, error) {
	snapshot, panes, err := assembleTopology(topology)
	if err != nil {
		return Snapshot{}, err
	}
	ancestry := newCaptureAncestry(readNativeProcessLink)
	contains := func(child, ancestor int) bool {
		return ancestry.contains(ctx, child, ancestor)
	}
	if caller != nil {
		row, exists := panes[caller.pane]
		if !exists || !contains(caller.pid, int(row.Pane.PID)) {
			return Snapshot{}, ErrCaptureServerNotCurrent
		}
	}
	recordedPID := int(topology.Server.PID)
	pids := []int{recordedPID}
	seen := map[int]bool{recordedPID: true}
	addPID := func(pid int) {
		if !seen[pid] {
			pids = append(pids, pid)
			seen[pid] = true
		}
	}
	commands := make(map[string]SnapshotCommand)
	for _, pane := range snapshot.Panes {
		row := panes[pane.ID]
		addPID(int(row.Pane.PID))
		if command := decodeSnapshotCommandMarker(row.Command); command != nil && command.Owner.PID <= math.MaxInt32 {
			commands[pane.ID] = *command
			addPID(int(command.Owner.PID))
		}
	}
	starts := make(map[int]runtime.Incarnation, len(pids))
	for batch := range slices.Chunk(pids, 257) {
		observed, err := process.ObserveStarts(ctx, batch)
		if err != nil {
			return Snapshot{}, err
		}
		for pid, start := range observed {
			starts[pid] = start
		}
	}
	observed := starts[recordedPID]
	if observed.Start == "" {
		return Snapshot{}, errors.New("Workspace server process start could not be observed.")
	}
	snapshot.Server.Process = core.ProcessIncarnation{PID: uint64(observed.PID), StartIdentity: observed.Start}
	if expected != nil && !sameSnapshotServer(snapshot.Server, *expected) {
		return Snapshot{}, ErrCaptureServerChanged
	}

	rows, err := storage.ReadWorkspaceSocket(ctx, root, topology.Server.Socket)
	if err != nil {
		return Snapshot{}, err
	}
	bindings := make(map[core.BindingID]storage.WorkspaceIdentity, len(rows))
	for _, row := range rows {
		if row.Binding != nil {
			bindings[row.Binding.ID] = row
		}
	}
	byPane := recordedPanes(topology.Server, rows)
	for i := range snapshot.Panes {
		pane := &snapshot.Panes[i]
		row := panes[pane.ID]
		if mark := row.StandsFor; len(mark) <= standsForLimit {
			pane.StandsFor = mark
		}
		pane.Identity = snapshotIdentity(topology.Server, row.Pane, starts[int(row.Pane.PID)], bindings)
		if pane.Identity == nil {
			pane.Identity = unverifiedIdentity(topology.Server, row.Pane, starts[int(row.Pane.PID)], byPane[pane.ID], bindings)
		}
		if command, exists := commands[pane.ID]; exists {
			pid := int(command.Owner.PID)
			owner := starts[pid]
			if ctx.Err() == nil && owner.PID == pid && owner.Start == command.Owner.StartIdentity &&
				sys.TerminalForeground(row.TTY, pid) && contains(pid, int(row.Pane.PID)) {
				pane.Command = &command
			}
		}
	}
	if err := snapshot.keepOwed(ctx, root, topology.Server, panes); err != nil {
		return Snapshot{}, err
	}
	snapshot.standsForOpened(root, "tmux", snapshot.Server.Process)
	snapshot.CapturedAtMs = uint64(time.Now().UnixMilli())
	return snapshot, ctx.Err()
}

// keepOwed saves an owed member in the pane that a restore opened for it, also
// when it does not run there yet. A half restored team so stays one workspace.
// The pane belongs to whoever uses it now: another member, or any program that
// is not the pane's own idle shell.
func (s *Snapshot) keepOwed(ctx context.Context, root home.Root, server core.ServerEvidence, rows map[string]tmux.WorkspaceTopologyRow) error {
	if !slices.ContainsFunc(s.Panes, func(pane SnapshotPane) bool { return pane.Identity == nil && rows[pane.ID].StandsFor != "" }) {
		return nil
	}
	store, err := openSocketStore(root, server.Socket)
	if err != nil {
		return nil // Without a list nobody is known to be owed.
	}
	defer store.Close()
	list, err := readOwed(store, tmuxOwed(server.Socket))
	if err != nil {
		return nil
	}
	present := make(map[string]bool)
	for _, pane := range s.Panes {
		if pane.Identity != nil {
			present[pane.Identity.ID] = true
		}
	}
	bound, err := storage.ReadWorkspaceBound(ctx, root)
	if err != nil {
		return err
	}
	for _, row := range bound {
		if row.Binding.Server != server && row.Binding.Server.Host != "tmux" {
			present[string(row.Identity.ID)] = true // It moved to another host.
		}
	}
	for i := range s.Panes {
		pane := &s.Panes[i]
		row := rows[pane.ID]
		if pane.Identity != nil || pane.Command != nil || row.StandsFor == "" {
			continue
		}
		member := savedInPane(list, row.StandsFor, restoredFrom(s.Server, pane.ID))
		if member == nil || present[member.ID] || !sys.TerminalForeground(row.TTY, int(row.Pane.PID)) {
			continue
		}
		present[member.ID] = true
		member.Ended, member.Unverified = true, nil
		pane.Identity = member
	}
	return nil
}

func snapshotIdentity(server core.ServerEvidence, evidence core.PaneObservation, start runtime.Incarnation, bindings map[core.BindingID]storage.WorkspaceIdentity) *SnapshotIdentity {
	marker := evidence.Marker
	if marker == nil || server.ID == "" || start.PID != int(evidence.PID) || start.Start == "" {
		return nil
	}
	record := bindings[marker.BindingID]
	binding := record.Binding
	if binding == nil || binding.IdentityID != record.Identity.ID || binding.Server != server || binding.PaneID != evidence.ID ||
		binding.PanePID != evidence.PID || binding.PaneIncarnation == nil || *binding.PaneIncarnation != start.Start ||
		!binding.OwnsMarker(record.Identity.ID, marker) {
		return nil
	}
	identity := snapshotRecordedIdentity(record)
	return &identity
}

// recordedPanes finds the member recorded in each pane of this very server. A
// restarted server gives the same pane IDs out again on the same socket, and
// the rows of the old one stay until something reads those members.
func recordedPanes(server core.ServerEvidence, rows []storage.WorkspaceIdentity) map[string]storage.WorkspaceIdentity {
	panes := make(map[string]storage.WorkspaceIdentity, len(rows))
	for _, row := range rows {
		if row.Binding != nil && row.Binding.Server == server {
			panes[row.Binding.PaneID] = row
		}
	}
	return panes
}

// unverifiedIdentity keeps the member that TMT recorded in this pane when the
// pane cannot prove it: a missing proof must not save an empty shell. The same
// server never gives a pane ID out twice, and the pane still runs its first
// process, so the pane is the recorded one. A pane that another binding of this
// store has marked, or that runs another process, is not. A marker that no
// binding here knows came from another TMT store and proves nothing.
func unverifiedIdentity(server core.ServerEvidence, evidence core.PaneObservation, start runtime.Incarnation, record storage.WorkspaceIdentity,
	bindings map[core.BindingID]storage.WorkspaceIdentity,
) *SnapshotIdentity {
	binding, marker := record.Binding, evidence.Marker
	if binding == nil || binding.IdentityID != record.Identity.ID || binding.Server != server || binding.PaneID != evidence.ID ||
		binding.PanePID != evidence.PID ||
		start.Start != "" && core.IncarnationsDiffer(binding.PaneIncarnation, &start.Start) {
		return nil
	}
	if marker != nil && marker.BindingID != binding.ID {
		if _, known := bindings[marker.BindingID]; known {
			return nil
		}
	}
	reason := "pane_marker"
	if start.Start == "" || binding.PaneIncarnation == nil {
		reason = "pane_start"
	}
	identity := snapshotRecordedIdentity(record)
	identity.Unverified = &reason
	return &identity
}

// snapshotRecordedIdentity projects the durable identity only after the
// caller admits the binding and live terminal evidence.
func snapshotRecordedIdentity(record storage.WorkspaceIdentity) SnapshotIdentity {
	identity := SnapshotIdentity{
		ID: string(record.Identity.ID), Name: string(record.Identity.Name), Lifetime: string(record.Identity.Lifetime),
		Binding: string(record.Binding.ID), Channel: record.Channel, Ended: record.Binding.Session.RuntimeState == "ended",
	}
	if remembered := record.Remembered; remembered != nil {
		harness, mode := string(remembered.Driver), string(remembered.Mode)
		identity.Harness, identity.Mode = &harness, &mode
		identity.Session = &remembered.ProviderSession
	} else if record.PreferredDriver != nil {
		harness := string(*record.PreferredDriver)
		identity.Harness = &harness
	}
	return identity
}

func assembleTopology(topology tmux.WorkspaceTopology) (Snapshot, map[string]tmux.WorkspaceTopologyRow, error) {
	snapshot := Snapshot{Server: SnapshotServer{Socket: topology.Server.Socket}}
	if id := topology.Server.ID; id != "" {
		snapshot.Server.ID = &id
	}
	sessions := make(map[string]*SnapshotSession)
	sessionLinks := make(map[string]map[uint64]SnapshotLink)
	windows := make(map[string]SnapshotWindow)
	panes := make(map[string]tmux.WorkspaceTopologyRow)
	for _, row := range topology.Rows {
		session := sessions[row.SessionID]
		if session == nil {
			session = &SnapshotSession{ID: row.SessionID, Name: row.SessionName}
			sessions[row.SessionID] = session
			sessionLinks[row.SessionID] = make(map[uint64]SnapshotLink)
		}
		links := sessionLinks[row.SessionID]
		link := SnapshotLink{Index: row.WindowIndex, Window: row.WindowID, Active: row.WindowActive}
		if prior, found := links[link.Index]; session.Name != row.SessionName || found && prior != link {
			return Snapshot{}, nil, errWorkspaceTopology
		}
		links[link.Index] = link

		window := SnapshotWindow{ID: row.WindowID, Name: row.WindowName, Layout: row.Layout,
			VisibleLayout: row.VisibleLayout, Width: row.WindowWidth, Height: row.WindowHeight}
		if prior, found := windows[window.ID]; found {
			window.ActivePane = prior.ActivePane
			if window != prior {
				return Snapshot{}, nil, errWorkspaceTopology
			}
		}
		if row.PaneActive {
			if window.ActivePane != "" && window.ActivePane != row.Pane.ID {
				return Snapshot{}, nil, errWorkspaceTopology
			}
			window.ActivePane = row.Pane.ID
		}
		windows[window.ID] = window

		if prior, found := panes[row.Pane.ID]; found &&
			(snapshotPane(prior) != snapshotPane(row) || prior.Pane.PID != row.Pane.PID ||
				prior.BindingJSON != row.BindingJSON || prior.Command != row.Command || prior.TTY != row.TTY) {
			return Snapshot{}, nil, errWorkspaceTopology
		}
		panes[row.Pane.ID] = row
		if len(panes) > maxPanes || len(windows) > maxPanes || len(sessions) > maxPanes {
			return Snapshot{}, nil, errWorkspaceTopology
		}
	}
	for _, session := range sessions {
		for _, link := range sessionLinks[session.ID] {
			session.Windows = append(session.Windows, link)
		}
		slices.SortFunc(session.Windows, func(a, b SnapshotLink) int {
			if a.Index < b.Index {
				return -1
			}
			if a.Index > b.Index {
				return 1
			}
			return 0
		})
		snapshot.Sessions = append(snapshot.Sessions, *session)
	}
	for _, window := range windows {
		snapshot.Windows = append(snapshot.Windows, window)
	}
	for _, row := range panes {
		snapshot.Panes = append(snapshot.Panes, snapshotPane(row))
	}
	slices.SortFunc(snapshot.Sessions, func(a, b SnapshotSession) int { return strings.Compare(a.ID, b.ID) })
	slices.SortFunc(snapshot.Windows, func(a, b SnapshotWindow) int { return strings.Compare(a.ID, b.ID) })
	slices.SortFunc(snapshot.Panes, func(a, b SnapshotPane) int { return strings.Compare(a.ID, b.ID) })
	if !snapshot.consistent() {
		return Snapshot{}, nil, errWorkspaceTopology
	}
	return snapshot, panes, nil
}

func snapshotPane(row tmux.WorkspaceTopologyRow) SnapshotPane {
	return SnapshotPane{ID: row.Pane.ID, Window: row.WindowID, Index: row.PaneIndex,
		Left: row.Left, Top: row.Top, Width: row.Width, Height: row.Height, Cwd: row.CWD}
}
