package workspace

import (
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Holds lists the members whose saved pane is here although they are not: they
// moved to another host, or a newer snapshot opens them.
func (s Source) Holds() map[string]bool {
	held := make(map[string]bool)
	for _, pane := range s.Document.Snapshot.Panes {
		if pane.LeftBy != "" {
			held[pane.LeftBy] = true
		}
	}
	return held
}

// TakeBack puts these members, as the other snapshot saved them, into the panes
// that they had here.
func (s Source) TakeBack(from Source, members map[string]bool) Source {
	panes := slices.Clone(s.Document.Snapshot.Panes)
	back := make(map[string]bool)
	for _, saved := range from.Document.Snapshot.Panes {
		if saved.Identity == nil || saved.Command != nil || !members[saved.Identity.ID] || back[saved.Identity.ID] {
			continue
		}
		for i := range panes {
			if panes[i].LeftBy != saved.Identity.ID {
				continue
			}
			identity := *saved.Identity
			panes[i].Identity, panes[i].LeftBy, back[identity.ID] = &identity, "", true
			if saved.Cwd != "" {
				panes[i].Cwd = saved.Cwd
			}
			break
		}
	}
	s.Document.Snapshot.Panes = panes
	return s
}

// WithoutLeftWindows leaves out the windows that held only these members, who
// open somewhere else.
func (s Source) WithoutLeftWindows(members map[string]bool) Source {
	windows := make(map[string]bool)
	for _, pane := range s.Document.Snapshot.Panes {
		windows[pane.Window] = windows[pane.Window] || pane.LeftBy == "" || !members[pane.LeftBy]
	}
	s.Document.Snapshot = s.Document.Snapshot.inWindows(windows)
	return s
}

// WithoutPlainOf leaves out the plain panes that these snapshots bring back: the
// ones that a restore opened for a pane there, and those that one there was
// opened for.
func (s Source) WithoutPlainOf(others []Source) Source {
	var opened []Snapshot
	for _, other := range others {
		opened = append(opened, other.Document.Snapshot)
	}
	there := standingPanes(opened)
	snapshot := &s.Document.Snapshot
	snapshot.Panes = slices.DeleteFunc(slices.Clone(snapshot.Panes), func(pane SnapshotPane) bool {
		return pane.Identity == nil && pane.Command == nil && (there[restoredFrom(snapshot.Server, pane.ID)] || there[pane.StandsFor])
	})
	return s
}

// standingPanes names each pane of these snapshots, and the one it stands for.
func standingPanes(snapshots []Snapshot) map[string]bool {
	there := make(map[string]bool)
	for _, snapshot := range snapshots {
		for _, pane := range snapshot.Panes {
			there[restoredFrom(snapshot.Server, pane.ID)] = true
			if pane.StandsFor != "" {
				there[pane.StandsFor] = true
			}
		}
	}
	return there
}

// standsForOpened marks the panes that a restore opened as tabs, which the host
// itself does not remember.
func (s *Snapshot) standsForOpened(root home.Root, hostName string, server core.ProcessIncarnation) {
	marks := make(map[string]string)
	for mark, pane := range readOpened(root, hostName, server).Panes {
		if len(mark) <= standsForLimit {
			marks[pane] = mark
		}
	}
	for i := range s.Panes {
		pane := &s.Panes[i]
		native := pane.Native
		if native == "" {
			native = pane.ID
		}
		if pane.StandsFor == "" {
			pane.StandsFor = marks[native]
		}
	}
}
