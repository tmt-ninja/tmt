package workspace

import (
	"context"
	"errors"
	"maps"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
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

type liveTmuxHost struct {
	fakeOpenHost
	client tmux.Client
	socket string
}

func (h *liveTmuxHost) LiveTmux(ctx context.Context) (*tmux.WorkspaceRestoreHost, error) {
	return h.client.BeginWorkspaceRestore(ctx, h.socket)
}

// In tmux a restore opens whole sessions, and none that is open already.
func TestWindowsThatAreOpenInTmuxStayClosedElsewhere(t *testing.T) {
	server := tmuxtest.Start(t)
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	server.Run("new-session", "-d", "-s", "open", "/bin/sh")
	own := &liveTmuxHost{client: tmux.Client{Path: path, Process: &restoreFenceRunner{path: path}}, socket: server.Socket}
	live, err := own.LiveTmux(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	id := strings.TrimSpace(server.Run("display-message", "-p", "-t", "open", "#{session_id}"))
	saved := Snapshot{
		Server: SnapshotServer{Socket: server.Socket, Process: live.Process()},
		Sessions: []SnapshotSession{{ID: id, Name: "first", Windows: []SnapshotLink{{Window: "@70"}}},
			{ID: "$71", Name: "gone", Windows: []SnapshotLink{{Window: "@71"}}}},
		Panes: []SnapshotPane{{ID: "%70", Window: "@70"}, {ID: "%71", Window: "@71"}, {ID: "%72", Window: "@71", Identity: &SnapshotIdentity{ID: placeAnn, Name: "ann"}}},
	}
	closed := func() string {
		t.Helper()
		found := Source{Host: "tmux", Document: Document{Snapshot: saved}}.Closed(t.Context(), home.Root{}, own)
		return strings.Join(slices.Sorted(maps.Keys(found)), " ")
	}
	if got := closed(); got != "%70" {
		t.Fatalf("the saved server runs on: %q stay closed", got)
	}
	// Another server that opened nothing of this workspace, and then a part of it.
	saved.Server.Process.PID++
	if got := closed(); got != "" {
		t.Fatalf("another server: %q stay closed", got)
	}
	server.Run("set-option", "-t", "open", flavor.OptionNamespace+"workspace-restored", restoredFrom(saved.Server, "$71"))
	if got := closed(); got != "%71" {
		t.Fatalf("a server where it was restored: %q stay closed", got)
	}
	// No tmux server runs: a restore starts one and opens everything.
	own.socket = filepath.Join(filepath.Dir(server.Socket), "none")
	if got := closed(); got != "" {
		t.Fatalf("no server: %q stay closed", got)
	}
}
