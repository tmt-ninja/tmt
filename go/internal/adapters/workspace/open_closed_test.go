package workspace

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

type silentHost struct{ fakeOpenHost }

func (*silentHost) Observe(context.Context) (core.ProcessIncarnation, map[string]bool, bool, error) {
	return core.ProcessIncarnation{}, nil, false, errors.New("not running")
}

// Another host opens a pane without a member only where the saved host would.
func TestPanesThatTheirOwnHostWouldNotOpenStayClosed(t *testing.T) {
	saved := driverSnapshot(driverLayout(workSession()), nil)
	member := &saved.Panes[slices.IndexFunc(saved.Panes, func(pane SnapshotPane) bool { return pane.Native == "a" })]
	member.Identity = &SnapshotIdentity{ID: placeAnn, Name: "ann"}
	source := Source{Host: "rex", Socket: driverSocket, Document: Document{Snapshot: saved}}
	later := core.ProcessIncarnation{PID: 71, StartIdentity: "later"}
	panes := func() map[string]bool {
		return map[string]bool{"a": true, "b": true, "c": true, "d": true, "f": true}
	}
	for name, test := range map[string]struct {
		host OpenHost
		want string
	}{
		"a restarted server that lost z": {&placeHost{fakeOpenHost: fakeOpenHost{server: later, panes: panes()}, id: "server-1"}, "a z"},
		"a server that ran on":           {&placeHost{fakeOpenHost: fakeOpenHost{server: saved.Server.Process, panes: panes()}, id: "server-1"}, "a"},
		"another server":                 {&placeHost{fakeOpenHost: fakeOpenHost{server: later, panes: panes()}, id: "server-2"}, "a b c d f z"},
		"a host that does not run":       {&silentHost{}, "a"},
	} {
		root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
		closed := source.Closed(t.Context(), root, test.host)
		left := source.LeaveClosed(closed)
		var open []string
		for _, pane := range left.Document.Snapshot.Panes {
			open = append(open, pane.Native)
		}
		slices.Sort(open)
		if got := strings.Join(open, " "); got != test.want || left.NotOpened != len(saved.Panes)-len(open) || left.NotOpened != len(closed) {
			t.Errorf("%s: another host opens %q, want %q; %d not opened of %v", name, got, test.want, left.NotOpened, slices.Collect(maps.Keys(closed)))
		}
	}
	if len(source.Document.Snapshot.Panes) != 6 || source.NotOpened != 0 {
		t.Fatal("the caller's snapshot changed")
	}
}
