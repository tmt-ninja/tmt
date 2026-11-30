package storage

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestReadDiscoveryLeavesMissingHomeAbsent(t *testing.T) {
	root := testRoot(t)
	page, err := ReadDiscovery(t.Context(), root, "tmux", "/tmp/fixture.sock")
	if err != nil || page.Entries == nil || len(page.Entries) != 0 || page.Truncated {
		t.Fatalf("discovery of missing home = %+v, %v", page, err)
	}
	if _, err := os.Lstat(root.Dir); !os.IsNotExist(err) {
		t.Fatalf("missing home stat = %v", err)
	}
}

func TestReadDiscoveryPreservesOwnershipAndFiltersHostSocket(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	first := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	old := reservationFixture(bindingID2, bindingOtherID, "%1")
	old.Target.Server.ID = "old-server"
	second := publishBindingFixture(t, store, old)
	root := home.Root{Dir: filepath.Dir(store.path), Database: store.path}
	disk, err := os.ReadFile(root.Database)
	if err != nil {
		t.Fatal(err)
	}
	wal, err := os.ReadFile(root.Database + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	page, err := ReadDiscovery(t.Context(), root, first.Server.Host, first.Server.Socket)
	if err != nil || page.Truncated || len(page.Entries) != 2 {
		t.Fatalf("discovery = %+v, %v", page, err)
	}
	bindings := map[core.IdentityID]DiscoveryEntry{}
	for _, entry := range page.Entries {
		bindings[entry.Identity.ID] = entry
	}
	for _, want := range []struct {
		binding core.Binding
		name    string
	}{{first, "Alice"}, {second, "Bob"}} {
		got := bindings[want.binding.IdentityID]
		if !reflect.DeepEqual(got.Binding, want.binding) || string(got.Identity.Name) != want.name {
			t.Fatalf("discovery entry = %+v, want %s and %+v", got, want.name, want.binding)
		}
	}
	for _, target := range [][2]string{{"herdr", first.Server.Socket}, {first.Server.Host, "/tmp/other.sock"}} {
		page, err := ReadDiscovery(t.Context(), root, target[0], target[1])
		if err != nil || len(page.Entries) != 0 || page.Truncated {
			t.Fatalf("discovery on %v = %+v, %v", target, page, err)
		}
	}
	assertFootprintFile(t, root.Database, disk)
	assertFootprintFile(t, root.Database+"-wal", wal)

	// The live bindings are committed in WAL. Copy the DB and WAL alone to
	// model an offline store whose shared-memory index is absent.
	copyRoot := testRoot(t)
	writeFootprintFixture(t, copyRoot.Dir, filepath.Base(copyRoot.Database), string(disk))
	writeFootprintFixture(t, copyRoot.Dir, filepath.Base(copyRoot.Database)+"-wal", string(wal))
	copied, err := ReadDiscovery(t.Context(), copyRoot, first.Server.Host, first.Server.Socket)
	if err != nil || !reflect.DeepEqual(copied, page) {
		t.Fatalf("discovery from the unindexed WAL = %+v, %v, want %+v", copied, err, page)
	}
	assertFootprintFile(t, copyRoot.Database, disk)
	assertFootprintFile(t, copyRoot.Database+"-wal", wal)
	for _, suffix := range []string{"-shm", "-journal"} {
		if _, err := os.Lstat(copyRoot.Database + suffix); !os.IsNotExist(err) {
			t.Fatalf("unindexed discovery sidecar %s: %v", suffix, err)
		}
	}

	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	// Core's explicit close checkpoint copies the frames to the database,
	// while native no-checkpoint-on-close can leave empty sidecars behind.
	// Copy only the checkpointed database to exercise the no-sidecar path.
	checkpointed, err := os.ReadFile(root.Database)
	if err != nil {
		t.Fatal(err)
	}
	noWALRoot := testRoot(t)
	writeFootprintFixture(t, noWALRoot.Dir, filepath.Base(noWALRoot.Database), string(checkpointed))
	withoutWAL, err := ReadDiscovery(t.Context(), noWALRoot, first.Server.Host, first.Server.Socket)
	if err != nil || !reflect.DeepEqual(withoutWAL, page) {
		t.Fatalf("discovery without WAL = %+v, %v, want %+v", withoutWAL, err, page)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(noWALRoot.Database + suffix); !os.IsNotExist(err) {
			t.Fatalf("read-only discovery created %s or could not inspect it: %v", suffix, err)
		}
	}
}

func TestReadDiscoveryAppliesNativeCapAndRequiresCurrentSchema(t *testing.T) {
	parallelStorageFixture(t)
	store := testStorage(t)
	root := home.Root{Dir: filepath.Dir(store.path), Database: store.path}
	ctx := t.Context()
	const socket = "/tmp/fixture.sock"
	if err := store.transact(ctx, false, func(r records) error {
		for n := 0; n <= discoveryEntryLimit+1; n++ {
			id := fmt.Sprintf("f54672ae-5a6f-4d3b-92a6-%012d", n)
			name := fmt.Sprintf("worker-%03d", n)
			identity := core.Identity{ID: core.IdentityID(id), Name: core.Name(name), CanonicalName: name, Lifetime: core.LifetimeSaved}
			if err := r.Identities().Insert(identity, 1000); err != nil {
				return err
			}
			if _, err := r.exec(`INSERT INTO bindings
				(id, identity_id, transport, socket_path, server_id, server_pid, server_start_time,
				 pane_id, pane_pid, bound_at, last_verified_at)
				VALUES (?, ?, 'tmux', ?, 'server', 456, 'server-start', ?, 789, '1000', '1000')`,
				id, id, socket, fmt.Sprintf("%%%03d", n)); err != nil {
				return err
			}
			if n == 0 {
				if _, err := r.exec("UPDATE identities SET retired_at_ms=2000 WHERE id=?", id); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	page, err := ReadDiscovery(ctx, root, "tmux", socket)
	if err != nil || !page.Truncated || len(page.Entries) != discoveryEntryLimit {
		t.Fatalf("discovery cap: %d entries, truncated %t, error %v", len(page.Entries), page.Truncated, err)
	}
	for n, entry := range page.Entries {
		if want := fmt.Sprintf("%%%03d", n+1); entry.Binding.PaneID != want {
			t.Fatalf("discovery entry %d pane = %s, want %s", n, entry.Binding.PaneID, want)
		}
	}
	if err := store.transact(ctx, false, func(r records) error {
		_, err := r.exec("INSERT INTO _migrations (version, name, applied_at) VALUES (?, 'future', '1000')", SchemaVersion+1)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadDiscovery(ctx, root, "tmux", socket); err == nil {
		t.Fatal("discovery accepted future schema")
	}
}

func TestReadExternalDiscoveryReadsOnlyExactRecordedServer(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	server := core.ServerEvidence{Host: "herdr", Socket: "/tmp/herdr.sock", PID: 41, StartTime: "Tue 22:09", ID: "caller value"}
	missing := testRoot(t)
	page, err := ReadExternalDiscovery(ctx, missing, server)
	if err != nil || page.ServerID != nil || page.Entries == nil || len(page.Entries) != 0 || page.Truncated {
		t.Fatalf("external discovery of missing database = %+v, %v", page, err)
	}
	if _, err := os.Lstat(missing.Dir); !os.IsNotExist(err) {
		t.Fatalf("missing home stat = %v", err)
	}

	store := testStorage(t)
	root := home.Root{Dir: filepath.Dir(store.path), Database: store.path}
	const recorded = "12345678-1234-4234-8234-123456789abc"
	insertServer := func(r records, id string, server core.ServerEvidence) error {
		_, err := r.exec(`INSERT INTO host_servers
			(server_id, host, socket_path, server_pid, server_start_time, first_seen_at_ms)
			VALUES (?, ?, ?, ?, ?, 1)`, id, server.Host, server.Socket, server.PID, server.StartTime)
		return err
	}
	if err := store.transact(ctx, false, func(r records) error {
		return insertServer(r, recorded, server)
	}); err != nil {
		t.Fatal(err)
	}

	page, err = ReadExternalDiscovery(ctx, root, server)
	if err != nil || page.ServerID == nil || *page.ServerID != recorded || len(page.Entries) != 0 || page.Truncated {
		t.Fatalf("recorded server without bindings = %+v, %v", page, err)
	}
	for _, candidate := range []core.ServerEvidence{
		{Host: "tmux", Socket: server.Socket, PID: server.PID, StartTime: server.StartTime},
		{Host: server.Host, Socket: "/tmp/other.sock", PID: server.PID, StartTime: server.StartTime},
		{Host: server.Host, Socket: server.Socket, PID: 42, StartTime: server.StartTime},
		{Host: server.Host, Socket: server.Socket, PID: server.PID, StartTime: "Tue 23:00"},
	} {
		page, err := ReadExternalDiscovery(ctx, root, candidate)
		if err != nil || page.ServerID != nil {
			t.Fatalf("unrecorded server %+v: %+v, %v", candidate, page, err)
		}
	}
	if err := store.transact(ctx, false, func(r records) error {
		uncommitted := server
		uncommitted.PID++
		if err := insertServer(r, "44444444-4444-4444-8444-444444444444", uncommitted); err != nil {
			return err
		}
		got, err := ReadExternalDiscovery(ctx, root, server)
		if err != nil || got.ServerID == nil || *got.ServerID != recorded {
			t.Fatalf("recorded server beside writer = %+v, %v", got, err)
		}
		got, err = ReadExternalDiscovery(ctx, root, uncommitted)
		if err != nil || got.ServerID != nil {
			t.Fatalf("uncommitted server visible = %+v, %v", got, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ordinary, err := ReadDiscovery(ctx, root, server.Host, server.Socket)
	if err != nil || ordinary.ServerID != nil {
		t.Fatalf("ordinary discovery unexpectedly read the server registry: %+v, %v", ordinary, err)
	}
}

// Maps native host_servers.rs::one_incarnation_keeps_its_id_and_a_restart_gets_a_new_one.
func TestHostServerIDKeepsFirstSeenAndFencesEachIncarnationField(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	store := testStorage(t)
	root := home.Root{Dir: filepath.Dir(store.path), Database: store.path}
	server := HostServerIncarnation{"herdr", "/tmp/herdr.sock", 41, "Tue 22:09"}
	allocate := func(incarnation HostServerIncarnation, nowMs uint64) string {
		t.Helper()
		id, err := store.HostServerID(ctx, incarnation, nowMs)
		if err != nil || !core.ValidUUID(id) || id[14] != '4' || !strings.ContainsRune("89ab", rune(id[19])) {
			t.Fatalf("record %+v = %q, %v", incarnation, id, err)
		}
		page, err := ReadExternalDiscovery(ctx, root, core.ServerEvidence{
			Host: incarnation.Host, Socket: incarnation.SocketPath, PID: incarnation.ServerPID, StartTime: incarnation.ServerStartTime,
		})
		if err != nil || page.ServerID == nil || *page.ServerID != id {
			t.Fatalf("discover %+v = %+v, %v", incarnation, page, err)
		}
		return id
	}

	first := allocate(server, 1)
	before, _, err := store.ReadChangeCursors(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if again := allocate(server, 2); again != first {
		t.Fatalf("same process got a different ID: %q then %q", first, again)
	}
	after, _, err := store.ReadChangeCursors(ctx)
	if err != nil || after != before {
		t.Fatalf("replay advanced the change cursor: %d -> %d, %v", before, after, err)
	}
	ids := map[string]bool{first: true}
	for _, distinct := range []HostServerIncarnation{
		{"herdr", server.SocketPath, server.ServerPID, "Tue 23:00"},
		{"herdr", server.SocketPath, server.ServerPID + 1, server.ServerStartTime},
		{"herdr", "/tmp/other.sock", server.ServerPID, server.ServerStartTime},
		{"other", server.SocketPath, server.ServerPID, server.ServerStartTime},
	} {
		id := allocate(distinct, 3)
		if ids[id] {
			t.Fatalf("%+v reused an ID from a different incarnation: %s", distinct, id)
		}
		ids[id] = true
	}
	if err := store.transact(ctx, true, func(r records) error {
		var firstSeen uint64
		if err := r.one("SELECT first_seen_at_ms FROM host_servers WHERE server_id=?", first).Scan(&firstSeen); err != nil {
			return err
		}
		if firstSeen != 1 {
			t.Fatalf("repeat changed first_seen_at_ms: %d", firstSeen)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
