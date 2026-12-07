package storage

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// TestCallerSessionPrechecksMatchNative pins native storage/context.rs's
// optional-discovery reads: a missing database refuses (native's failed
// read-only open), the tmux locator selects the one live binding on its
// pane and socket, a retired identity or another socket is no binding, the
// host bindings are sorted live IDs, and the remembered-session shortcut
// needs the running, proved binding to observe the same session.
func TestCallerSessionPrechecksMatchNative(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	missing := home.Root{Dir: filepath.Join(t.TempDir(), "absent")}
	missing.Database = filepath.Join(missing.Dir, filepath.Base(testRoot(t).Database))
	if _, err := ObservesProviderSession(ctx, missing, "claude", "s"); !errors.Is(err, errNoCallerSessionStore) {
		t.Fatalf("missing database shortcut: %v", err)
	}
	store := testStorage(t)
	root := home.Root{Dir: filepath.Dir(store.path), Database: store.path}
	const socket = "/tmp/fixture.sock"
	const session = "50fec1a2-581c-4adc-924d-15c31cef4da4"
	ids := []string{"f54672ae-5a6f-4d3b-92a6-000000000002", "f54672ae-5a6f-4d3b-92a6-000000000001"}
	if err := store.transact(ctx, false, func(r records) error {
		for n, id := range ids {
			identity := core.Identity{ID: core.IdentityID(id), Name: core.Name("worker" + id[len(id)-1:]),
				CanonicalName: "worker" + id[len(id)-1:], Lifetime: core.LifetimeSaved}
			if err := r.Identities().Insert(identity, 1000); err != nil {
				return err
			}
			if _, err := r.exec(`INSERT INTO bindings
				(id, identity_id, transport, socket_path, server_id, server_pid, server_start_time,
				 pane_id, pane_pid, bound_at, last_verified_at)
				VALUES (?, ?, 'tmux', ?, 'server', 456, 'server-start', ?, 789, '1000', '1000')`,
				id, id, socket, []string{"%2", "%1"}[n]); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	socketValue := socket
	binding, err := CallerSessionBinding(ctx, root, []PaneLocator{{Host: "tmux", Pane: "%1", Socket: &socketValue}})
	if err != nil || binding == nil || string(binding.IdentityID) != ids[1] {
		t.Fatalf("tmux locator = %+v, %v", binding, err)
	}
	other := "/tmp/other.sock"
	if binding, err := CallerSessionBinding(ctx, root, []PaneLocator{{Host: "tmux", Pane: "%1", Socket: &other}}); err != nil || binding != nil {
		t.Fatalf("another socket = %+v, %v", binding, err)
	}
	if binding, err := CallerSessionBinding(ctx, root, []PaneLocator{
		{Host: "tmux", Pane: "%1", Socket: &socketValue}, {Host: "tmux", Pane: "%2", Socket: &socketValue},
	}); err != nil || binding != nil {
		t.Fatalf("disagreeing locators = %+v, %v", binding, err)
	}
	hosts, err := CallerSessionHostBindings(ctx, root, "tmux")
	if err != nil || len(hosts) != 2 || hosts[0] != ids[1] || hosts[1] != ids[0] {
		t.Fatalf("host bindings = %q, %v", hosts, err)
	}
	if observed, err := ObservesProviderSession(ctx, root, "claude", session); err != nil || observed {
		t.Fatalf("unrecorded shortcut = %v, %v", observed, err)
	}
	if err := store.transact(ctx, false, func(r records) error {
		if _, err := r.exec(`UPDATE identities SET retired_at_ms = 2000 WHERE id = ?`, ids[1]); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if binding, err := CallerSessionBinding(ctx, root, []PaneLocator{{Host: "tmux", Pane: "%1", Socket: &socketValue}}); err != nil || binding != nil {
		t.Fatalf("retired identity = %+v, %v", binding, err)
	}
}
