package workspace

import (
	"math"
	"strconv"
)

type restoreLiveSession struct {
	name        string
	marker      string
	freshWindow *uint64
}

type restoreLink struct {
	index  uint64
	window string
	create bool
	active bool
}

type restoreSessionPlan struct {
	recorded   SnapshotSession
	action     string
	name       string
	seedWindow string
	bootstrap  *uint64
	links      []restoreLink
}

func restoredSessionMarker(snapshot Snapshot, session SnapshotSession) string {
	return strconv.FormatUint(snapshot.CapturedAtMs, 10) + "/" + session.ID
}

// planRestoreSessions allocates names and links after geometry admission. Only
// windows created by this invocation can become reusable shared windows.
func planRestoreSessions(snapshot Snapshot, live []restoreLiveSession) ([]restoreSessionPlan, error) {
	result := make([]restoreSessionPlan, 0, len(snapshot.Sessions))
	created := make(map[string]bool, len(snapshot.Windows))
	taken, markers := make(map[string]bool), make(map[string]bool)
	byName := make(map[string]restoreLiveSession, len(live))
	for _, row := range live {
		taken[row.name], markers[row.marker], byName[row.name] = true, true, row
	}
	for _, session := range snapshot.Sessions {
		taken[session.Name] = true
	}

	for _, session := range snapshot.Sessions {
		item := restoreSessionPlan{recorded: session, name: session.Name}
		if markers[restoredSessionMarker(snapshot, session)] {
			item.action = "skip_existing"
			result = append(result, item)
			continue
		}
		found, exists := byName[session.Name]
		if found.freshWindow != nil {
			item.action = "merge"
		} else {
			item.action = "create"
			if exists {
				item.name = restoredBeside(session.Name, taken)
				taken[item.name] = true
			}
			for _, link := range session.Windows {
				if !created[link.Window] {
					item.seedWindow = link.Window
					break
				}
			}
			if item.seedWindow == "" {
				index, ok := unusedRestoreIndex(session.Windows)
				if !ok {
					return nil, errRestoreTopology
				}
				item.bootstrap = &index
			}
		}
		for offset, link := range session.Windows {
			index := link.Index
			if found.freshWindow != nil {
				add := 1 + uint64(offset)
				if *found.freshWindow > math.MaxInt32-add {
					return nil, errRestoreTopology
				}
				index = *found.freshWindow + add
			}
			item.links = append(item.links, restoreLink{index: index, window: link.Window,
				create: !created[link.Window], active: link.Active})
			created[link.Window] = true
		}
		result = append(result, item)
	}
	return result, nil
}

func restoredBeside(name string, taken map[string]bool) string {
	base := name + "-restored"
	result := base
	for number := 2; taken[result]; number++ {
		result = base + "-" + strconv.Itoa(number)
	}
	return result
}

func unusedRestoreIndex(links []SnapshotLink) (uint64, bool) {
	used := make(map[uint64]bool, len(links))
	for _, link := range links {
		used[link.Index] = true
	}
	for index := uint64(0); index <= maxPanes; index++ {
		if !used[index] {
			return index, true
		}
	}
	return 0, false
}
