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

// placeHost is a host whose panes outlive a restart. Unused are the panes where
// only a new shell is.
type placeHost struct {
	fakeOpenHost
	id     string
	unused map[string]bool
	typed  []string
	after  func()
}

func (h *placeHost) SameServer(_ context.Context, saved SnapshotServer) bool {
	return *saved.ID == h.id
}

func (h *placeHost) StartAt(ctx context.Context, _ SnapshotServer, pane, command string, ready func(context.Context) bool) (bool, error) {
	if !h.unused[pane] || !ready(ctx) {
		return false, nil
	}
	h.typed = append(h.typed, pane+"|"+command)
	h.after()
	return true, nil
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

func TestOnlyTheLastPlaceOfAMemberIsUsedAgain(t *testing.T) {
	world := newPlaceWorld(t)
	nobody := func(context.Context, core.Identity, core.Binding) (bool, error) { return false, nil }
	if !world.source.ownPane(t.Context(), world.root, world.pane(), nobody) {
		t.Fatal("the last place of a member that runs nowhere is not used")
	}
	running := func(context.Context, core.Identity, core.Binding) (bool, error) { return true, nil }
	unknown := func(context.Context, core.Identity, core.Binding) (bool, error) {
		return false, context.DeadlineExceeded
	}
	for name, check := range map[string]MemberRunning{"a running member": running, "an unknown one": unknown, "no check": nil} {
		if world.source.ownPane(t.Context(), world.root, world.pane(), check) {
			t.Fatalf("%s starts in its pane", name)
		}
	}
	for name, change := range map[string]func(*Snapshot, *SnapshotPane){
		"a later binding of the member": func(_ *Snapshot, pane *SnapshotPane) { pane.Identity.Binding = "another" },
		"another member":                func(_ *Snapshot, pane *SnapshotPane) { pane.Identity.ID = "another" },
		"another pane":                  func(_ *Snapshot, pane *SnapshotPane) { pane.Native = "b" },
		"another run of the server":     func(saved *Snapshot, _ *SnapshotPane) { saved.Server.Process.PID++ },
	} {
		source, pane := world.source, world.pane()
		change(&source.Document.Snapshot, &pane)
		if source.ownPane(t.Context(), world.root, pane, nobody) {
			t.Fatalf("%s: the pane is used", name)
		}
	}
	// Whoever went to another host may come back, but not beside a living agent
	// there, or from another pane or server of this one.
	saved := world.pane()
	for _, moved := range []struct {
		name, set string
		check     MemberRunning
		want      bool
	}{
		{"back from tmux", "transport='tmux',socket_path='/tmp/t',pane_id='%1',server_pid=9", nobody, true},
		{"back from the built-in host", "transport='pty',socket_path='/s/pty/1.sock',pane_id='pty_1'", nobody, true},
		{"its agent runs there", "", running, false},
		{"nobody knows", "", unknown, false},
		{"another pane of this host", "transport='rex',socket_path='" + driverSocket + "',pane_id='b'", nobody, false},
		{"another server of this host", "transport='rex',socket_path='/other',pane_id='a'", nobody, false},
	} {
		if moved.set != "" {
			world.exec("UPDATE bindings SET " + moved.set + " WHERE identity_id='" + placeAnn + "'")
		}
		if got := world.source.ownPane(t.Context(), world.root, saved, moved.check); got != moved.want {
			t.Fatalf("%s: the pane is used: %t", moved.name, got)
		}
	}
	world.exec("UPDATE bindings SET transport='tmux',socket_path='/tmp/t',pane_id='%1' WHERE identity_id='" + placeAnn + "'")
	world.bind(placeBob, "bob", "b-bob", "second", core.ServerEvidence{Host: "rex", Socket: driverSocket, PID: 71, StartTime: "later"})
	if world.source.ownPane(t.Context(), world.root, world.pane(), nobody) {
		t.Fatal("a pane that two members name is used")
	}
}

const placeAnn, placeBob = "60000000-0000-4000-8000-000000000001", "60000000-0000-4000-8000-000000000002"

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

func (w *placeWorld) exec(statement string) {
	w.t.Helper()
	db, err := sql.Open("sqlite", w.root.Database)
	if err != nil {
		w.t.Fatal(err)
	}
	_, err = db.ExecContext(w.t.Context(), statement)
	if err := errors.Join(err, db.Close()); err != nil {
		w.t.Fatal(err)
	}
}

func (w *placeWorld) pane() SnapshotPane {
	for _, pane := range w.source.Document.Snapshot.Panes {
		if pane.Native == "a" {
			identity := *pane.Identity
			pane.Identity = &identity
			return pane
		}
	}
	w.t.Fatal("the fixture lacks pane a")
	return SnapshotPane{}
}

func TestAMemberStartsInItsOwnPaneOrInANewTab(t *testing.T) {
	for _, unused := range []bool{true, false} {
		world := newPlaceWorld(t)
		host := &placeHost{fakeOpenHost: fakeOpenHost{server: core.ProcessIncarnation{PID: 71, StartIdentity: "later"},
			panes: map[string]bool{"a": true, "b": true, "c": true, "d": true, "f": true, "z": true}}, id: "server-1", unused: map[string]bool{"a": unused}}
		nobody := func(context.Context, core.Identity, core.Binding) (bool, error) { return false, nil }
		// Nobody answers the start, so the wait for it ends at once.
		ctx, cancel := context.WithCancel(t.Context())
		host.after = cancel
		result, err := world.source.Open(ctx, world.root, "rex", host, "/opt/tmt", nobody)
		if err != nil {
			t.Fatal(err)
		}
		if typed := len(host.typed) == 1 && strings.HasPrefix(host.typed[0], "a|/usr/bin/env ") && strings.Contains(host.typed[0], "resume"); typed != unused {
			t.Fatalf("unused %t: typed %q: %+v", unused, host.typed, result.Panes[0].RestoreOmission)
		}
		if opened := len(host.calls); (opened == 0) != unused || opened > 1 {
			t.Fatalf("unused %t: opened %q", unused, host.calls)
		}
		if native := *result.Panes[0].Native; (native == "a") != unused {
			t.Fatalf("unused %t: the member is in %q", unused, native)
		}
	}
}
