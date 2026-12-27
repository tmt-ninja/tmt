package workspace

import (
	"context"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// tmuxOpenHost is an OpenHost that shows its live tmux server.
type tmuxOpenHost interface {
	LiveTmux(ctx context.Context) (*tmux.WorkspaceRestoreHost, error)
}

// holdsMember says that a restore starts a member in this pane.
func (p SnapshotPane) holdsMember() bool { return p.Identity != nil && p.Command == nil }

// Closed names the panes without a member that a restore in own, the host that
// saved them, would not open now: they are open there, a person closed them on a
// server that ran on, or the host does not answer.
func (s Source) Closed(ctx context.Context, root home.Root, own OpenHost) map[string]bool {
	closed := make(map[string]bool)
	isClosed, err := s.closedIn(ctx, root, own)
	for _, pane := range s.Document.Snapshot.Panes {
		if !pane.holdsMember() && pane.LeftBy == "" && (err != nil || isClosed(pane)) {
			closed[pane.ID] = true
		}
	}
	return closed
}

func (s Source) closedIn(ctx context.Context, root home.Root, own OpenHost) (func(SnapshotPane) bool, error) {
	saved := s.Document.Snapshot
	if s.Host == "tmux" {
		live, err := own.(tmuxOpenHost).LiveTmux(ctx)
		if err != nil {
			return nil, err
		}
		observed, err := live.RestoreSessions(ctx)
		if err != nil {
			return nil, err
		}
		rows, _ := liveRestoreSessions(observed)
		same := live.Process() == saved.Server.Process
		return func(pane SnapshotPane) bool {
			// It is missing only when no session that showed its window is open.
			return slices.ContainsFunc(saved.Sessions, func(session SnapshotSession) bool {
				return slices.ContainsFunc(session.Windows, func(link SnapshotLink) bool { return link.Window == pane.Window }) &&
					openSession(saved, session, rows, same)
			})
		}, nil
	}
	server, live, complete, err := own.Observe(ctx)
	if err != nil {
		return nil, err
	}
	opened := readOpened(root, s.Host, server)
	keeps, sameRun := s.keptBy(ctx, s.Host, own, server)
	return func(pane SnapshotPane) bool {
		_, known := opened.lookup(s.openKey(pane.ID), live, complete)
		return known || keeps && (sameRun || live[pane.Native] || !complete)
	}, nil
}

// LeaveClosed leaves these panes out, and counts them.
func (s Source) LeaveClosed(closed map[string]bool) Source {
	panes := slices.DeleteFunc(slices.Clone(s.Document.Snapshot.Panes), func(pane SnapshotPane) bool {
		return !pane.holdsMember() && closed[pane.ID]
	})
	s.NotOpened += len(s.Document.Snapshot.Panes) - len(panes)
	s.Document.Snapshot.Panes = panes
	return s
}
