package workspace

import (
	"math"
	"slices"
	"strconv"
	"strings"
)

type restoreLiveSession struct {
	id          string
	name        string
	marker      string
	freshWindow *uint64
	viewed      []string // the windows of a session that a view kept alive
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
	session    string // the live session to complete
	joins      bool   // the live session keeps its own mark
	seedWindow string
	bootstrap  *uint64
	links      []restoreLink
}

// restoreUnfinished starts the mark of a session whose restore has not
// completed. The saved session it stands for follows, so the next restore
// completes it instead of opening another one beside it.
const restoreUnfinished = "unfinished"

func unfinishedFrom(server SnapshotServer, id string) string {
	return restoreUnfinished + " " + restoredFrom(server, id)
}

// bootstrapMark names the placeholder pane of a session under construction.
func bootstrapMark(server SnapshotServer, id string) string {
	return "bootstrap " + restoredFrom(server, id)
}

// restoredFrom names a session or pane by the server it was saved on. It stays
// the same in every snapshot of that server, so a later restore recognises
// what an earlier one opened although the newest snapshot has changed.
func restoredFrom(server SnapshotServer, id string) string {
	if server.ID != nil {
		return *server.ID + "/" + id
	}
	incarnation := strconv.FormatUint(server.Process.PID, 10) + " " + server.Process.StartIdentity
	return digestHex([]byte(incarnation))[:16] + "/" + id
}

// openSession finds the live session that already is the saved one: the same
// session of the same server, one an earlier restore opened from it, or one a
// restore opened under its name from another snapshot of the same workspace. A
// session that a view kept alive has another id, but still the saved windows.
func openSession(snapshot Snapshot, session SnapshotSession, live []restoreLiveSession, sameServer bool) bool {
	marker := restoredFrom(snapshot.Server, session.ID)
	return slices.ContainsFunc(live, func(row restoreLiveSession) bool {
		return row.marker == marker || sameServer && holdsAny(row.viewed, session.Windows) || sameServer && row.id == session.ID ||
			row.name == session.Name && row.marker != "" && !strings.HasPrefix(row.marker, restoreUnfinished)
	})
}

func holdsAny(windows []string, links []SnapshotLink) bool {
	return slices.ContainsFunc(links, func(link SnapshotLink) bool { return slices.Contains(windows, link.Window) })
}

// planRestoreSessions allocates names and links after geometry admission. Only
// windows created by this invocation can become reusable shared windows.
//
// The rest of a workspace joins the live session of its name, whoever made it.
func planRestoreSessions(snapshot Snapshot, live []restoreLiveSession, sameServer, rest bool) ([]restoreSessionPlan, error) {
	result := make([]restoreSessionPlan, 0, len(snapshot.Sessions))
	created := make(map[string]bool, len(snapshot.Windows))
	taken := make(map[string]bool)
	byName := make(map[string]restoreLiveSession, len(live))
	for _, row := range live {
		taken[row.name], byName[row.name] = true, row
	}
	for _, session := range snapshot.Sessions {
		taken[session.Name] = true
	}

	for _, session := range snapshot.Sessions {
		item := restoreSessionPlan{recorded: session, name: session.Name}
		if there, exists := byName[session.Name]; rest && exists && there.freshWindow == nil {
			item.action, item.session, item.joins = "complete", there.id, true
			for _, link := range session.Windows {
				item.links = append(item.links, restoreLink{index: link.Index, window: link.Window, create: !created[link.Window]})
				created[link.Window] = true
			}
			result = append(result, item)
			continue
		}
		if openSession(snapshot, session, live, sameServer) {
			item.action = "skip_existing"
			result = append(result, item)
			continue
		}
		unfinished := slices.IndexFunc(live, func(row restoreLiveSession) bool {
			return row.marker == unfinishedFrom(snapshot.Server, session.ID)
		})
		found, exists := byName[session.Name]
		if unfinished >= 0 {
			item.action, item.name, item.session = "complete", live[unfinished].name, live[unfinished].id
			found = restoreLiveSession{}
		} else if found.freshWindow != nil {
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
