package workspace

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// placeHost is a host whose panes outlive a restart.
type placeHost struct {
	fakeOpenHost
	id    string
	after func()
}

func (h *placeHost) SameServer(_ context.Context, saved SnapshotServer) bool {
	return *saved.ID == h.id
}

func (h *placeHost) Open(ctx context.Context, session, directory, command string) (string, error) {
	if h.after != nil {
		defer h.after()
	}
	return h.fakeOpenHost.Open(ctx, session, directory, command)
}

func TestAPlainPaneOfTheSameServerIsNotOpenedTwice(t *testing.T) {
	saved := driverSnapshot(driverLayout(workSession()), nil)
	source := Source{Host: "rex", Socket: driverSocket, Document: Document{Snapshot: saved}}
	open := func(id string, server core.ProcessIncarnation) string {
		t.Helper()
		host := &placeHost{fakeOpenHost: fakeOpenHost{server: server, panes: map[string]bool{"a": true, "b": true, "c": true, "d": true, "f": true}}, id: id}
		// Another root, so that no earlier open is remembered.
		result, err := source.Open(t.Context(), storagetest.Seed(t, filepath.Join(t.TempDir(), "state")), "rex", host, "/opt/tmt", nil)
		if err != nil || result.Partial() {
			t.Fatalf("open = %+v, %v", result, err)
		}
		var opened []string
		for i, pane := range result.Panes {
			if pane.Status == "opened" {
				opened = append(opened, saved.Panes[i].Native)
			}
		}
		return strings.Join(opened, " ")
	}
	if got := open("server-1", core.ProcessIncarnation{PID: 71, StartIdentity: "later"}); got != "z" {
		t.Fatalf("a restarted server that lost z opened %q", got)
	}
	if got := open("server-1", saved.Server.Process); got != "" {
		t.Fatalf("a server that ran on, where z was closed, opened %q", got)
	}
	if got := open("server-2", core.ProcessIncarnation{PID: 71, StartIdentity: "later"}); got != "a b c f d z" {
		t.Fatalf("another server opened %q", got)
	}
}

const placeAnn = "60000000-0000-4000-8000-000000000001"

// placeWorld records ann in pane a of the server that was saved with her.
type placeWorld struct {
	t      *testing.T
	root   home.Root
	source Source
}

func newPlaceWorld(t *testing.T) *placeWorld {
	t.Helper()
	found := driverLayout(workSession())
	folder, place := t.TempDir(), found.Panes["a"]
	place.Cwd = &folder
	found.Panes["a"] = place
	row := driverRow(found, placeAnn, "a")
	world := &placeWorld{t: t, root: storagetest.Seed(t, filepath.Join(t.TempDir(), "state")), source: Source{Host: "rex", Socket: driverSocket,
		Document: Document{Snapshot: driverSnapshot(found, []storage.WorkspaceIdentity{row})}}}
	world.bind(placeAnn, "ann", string(row.Binding.ID), "first", found.Server)
	seedWorkspaceRevivalSession(t, t.Context(), world.root.Database, placeAnn, "70000000-0000-4000-8000-000000000001")
	return world
}

func (w *placeWorld) bind(id, name, binding, serverID string, server core.ServerEvidence) {
	w.t.Helper()
	db, err := sql.Open("sqlite", w.root.Database)
	if err != nil {
		w.t.Fatal(err)
	}
	_, identity := db.ExecContext(w.t.Context(), `INSERT INTO identities(id,name,canonical_name,lifetime,created_at,updated_at)
		VALUES (?,?,?,'saved','1970-01-01T00:00:01.000Z','1970-01-01T00:00:01.000Z')`, id, name, name)
	_, bound := db.ExecContext(w.t.Context(), `INSERT INTO bindings(id,identity_id,transport,socket_path,server_id,server_pid,server_start_time,
		pane_id,pane_pid,bound_at,last_verified_at) VALUES (?,?,?,?,?,?,?,'a',789,'1000','1000')`,
		binding, id, server.Host, server.Socket, serverID, server.PID, server.StartTime)
	if err := errors.Join(identity, bound, db.Close()); err != nil {
		w.t.Fatal(err)
	}
}

// A person may have typed in the old pane, and nothing can prove the opposite.
func TestAMemberNeverStartsInAPaneThatWasThere(t *testing.T) {
	world := newPlaceWorld(t)
	host := &placeHost{fakeOpenHost: fakeOpenHost{server: core.ProcessIncarnation{PID: 71, StartIdentity: "later"},
		panes: map[string]bool{"a": true, "b": true, "c": true, "d": true, "f": true, "z": true}}, id: "server-1"}
	nobody := func(context.Context, core.Identity, core.Binding) (bool, error) { return false, nil }
	// Nobody answers the start, so the wait for it ends at once.
	ctx, cancel := context.WithCancel(t.Context())
	host.after = cancel
	result, err := world.source.Open(ctx, world.root, "rex", host, "/opt/tmt", nobody)
	if err != nil {
		t.Fatal(err)
	}
	if native := *result.Panes[0].Native; len(host.calls) != 1 || native == "a" {
		t.Fatalf("the member is in %q: %q", native, host.calls)
	}
}
