package storage

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/schemacopy"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// previousStore is a store of the schema before this one, with one member and
// one message of theirs, as the version before leaves it.
func previousStore(t *testing.T, root home.Root) {
	t.Helper()
	if err := os.MkdirAll(root.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	withStoreConn(t, root.Database, func(conn *sql.Conn) {
		if err := configureWAL(t.Context(), conn); err != nil {
			t.Fatal(err)
		}
		if err := migrateVersions(t.Context(), conn, SchemaVersion-1); err != nil {
			t.Fatal(err)
		}
		execMigrationTest(t, conn, `INSERT INTO identities(id,name,canonical_name,created_at,updated_at) VALUES('m1','ada','ada','then','then');
			INSERT INTO kept_messages(owner_id,request_id,member_id,at_ms,body) VALUES('m1','r1','m1',1,'hello')`)
	})
}

func withStoreConn(t *testing.T, path string, use func(*sql.Conn)) {
	t.Helper()
	db, err := openSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	use(conn)
}

// requireStore checks the version of a store and that the member and the
// message are in it.
func requireStore(t *testing.T, path string, version int) {
	t.Helper()
	withStoreConn(t, path, func(conn *sql.Conn) {
		recorded, err := recordedThrough(t.Context(), conn)
		if err != nil || recorded != version {
			t.Fatalf("%s has version %d (%v), want %d", filepath.Base(path), recorded, err, version)
		}
		var name, body, check string
		if err := conn.QueryRowContext(t.Context(), `SELECT i.name, k.body FROM identities i JOIN kept_messages k ON k.owner_id=i.id`).Scan(&name, &body); err != nil || name != "ada" || body != "hello" {
			t.Fatalf("%s holds %q, %q (%v)", filepath.Base(path), name, body, err)
		}
		if err := conn.QueryRowContext(t.Context(), "PRAGMA integrity_check").Scan(&check); err != nil || check != "ok" {
			t.Fatalf("integrity = %q (%v)", check, err)
		}
	})
}

func requireOpens(t *testing.T, root home.Root) {
	t.Helper()
	store, err := Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
}

func previousCopy(root home.Root) string {
	version := SchemaVersion - 1
	return filepath.Join(root.Dir, schemacopy.Name(root.Database, uint32(version)))
}

func TestAStoreIsCopiedBeforeItsSchemaChanges(t *testing.T) {
	parallelStorageFixture(t)
	root := testRoot(t)
	previousStore(t, root)
	requireOpens(t, root)

	requireStore(t, root.Database, SchemaVersion)
	info, err := os.Lstat(previousCopy(root))
	if err != nil || info.Mode() != 0600 {
		t.Fatalf("copy = %v (%v)", info, err)
	}
	if _, err := os.Lstat(previousCopy(root) + ".partial"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial file: %v", err)
	}

	// The way back that the reference describes.
	for _, end := range []string{"-wal", "-shm"} {
		if err := os.Remove(root.Database + end); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
	if err := os.Rename(previousCopy(root), root.Database); err != nil {
		t.Fatal(err)
	}
	requireStore(t, root.Database, SchemaVersion-1)

	// And forward again.
	requireOpens(t, root)
	requireStore(t, root.Database, SchemaVersion)
	requireStore(t, previousCopy(root), SchemaVersion-1)
}

func TestANewAndACurrentStoreGetNoCopy(t *testing.T) {
	parallelStorageFixture(t)
	root := testRoot(t)
	for range 2 {
		requireOpens(t, root)
		if copies := schemacopy.List(root.Database); len(copies) != 0 {
			t.Fatalf("copies = %+v", copies)
		}
	}
}

func TestTheCopyIsMadeThroughALinkedDirectory(t *testing.T) {
	parallelStorageFixture(t)
	real := testRoot(t)
	previousStore(t, real)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real.Dir, link); err != nil {
		t.Fatal(err)
	}
	root := real
	root.Dir, root.Database = link, filepath.Join(link, filepath.Base(real.Database))
	requireOpens(t, root)
	requireStore(t, previousCopy(real), SchemaVersion-1)
}

func TestWithoutACopyTheStoreStaysAsItWas(t *testing.T) {
	parallelStorageFixture(t)
	for name, tc := range map[string]struct {
		arrange   func(*testing.T, home.Root)
		available func(cancel func()) func(string) (uint64, error)
		want      string
	}{
		"no room": {
			available: func(func()) func(string) (uint64, error) {
				return func(string) (uint64, error) { return 3 << 20, nil }
			},
			want: "Free some space on this disk, then run the command again.",
		},
		"the copy fails": {
			arrange: func(t *testing.T, root home.Root) {
				if err := os.MkdirAll(filepath.Join(previousCopy(root)+".partial", "in-the-way"), 0700); err != nil {
					t.Fatal(err)
				}
			},
			want: "could not save a copy of " + home.DatabaseName + " before updating it",
		},
		"stopped in the middle": {
			available: func(cancel func()) func(string) (uint64, error) {
				return func(path string) (uint64, error) { cancel(); return sys.AvailableFilesystemBytes(path) }
			},
			want: "context canceled",
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := testRoot(t)
			previousStore(t, root)
			if tc.arrange != nil {
				tc.arrange(t, root)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			available := sys.AvailableFilesystemBytes
			if tc.available != nil {
				available = tc.available(cancel)
			}
			_, err := openStorage(ctx, root, available)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("open = %v, want %q", err, tc.want)
			}
			if message, ok := UpdateProblem(err); !ok || !strings.Contains(message, "Nothing was changed") {
				t.Fatalf("problem = %q, %v", message, ok)
			}
			if copies := schemacopy.List(root.Database); len(copies) != 0 {
				t.Fatalf("copies = %+v", copies)
			}
			requireStore(t, root.Database, SchemaVersion-1)
		})
	}
}

func TestAPartialCopyOfAStoppedProgramIsReplaced(t *testing.T) {
	parallelStorageFixture(t)
	root := testRoot(t)
	previousStore(t, root)
	partial := previousCopy(root) + ".partial"
	if err := os.WriteFile(partial, []byte("half"), 0600); err != nil {
		t.Fatal(err)
	}
	requireOpens(t, root)
	requireStore(t, previousCopy(root), SchemaVersion-1)
	if _, err := os.Lstat(partial); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial file: %v", err)
	}
}

func TestProgramsThatOpenAnOldStoreAtOnceMakeOneCopy(t *testing.T) {
	parallelStorageFixture(t)
	root := testRoot(t)
	previousStore(t, root)
	var copies atomic.Int32
	var programs sync.WaitGroup
	for range 4 {
		programs.Go(func() {
			store, err := openStorage(t.Context(), root, func(path string) (uint64, error) {
				copies.Add(1)
				return sys.AvailableFilesystemBytes(path)
			})
			if err != nil {
				t.Error(err)
				return
			}
			if err := store.Close(); err != nil {
				t.Error(err)
			}
		})
	}
	programs.Wait()
	if got := copies.Load(); got != 1 {
		t.Fatalf("%d copies were made", got)
	}
	requireStore(t, root.Database, SchemaVersion)
	requireStore(t, previousCopy(root), SchemaVersion-1)
}

func TestTheNewCopyAndTheNewestBeforeItAreKept(t *testing.T) {
	parallelStorageFixture(t)
	root := testRoot(t)
	previousStore(t, root)
	for _, version := range []uint32{3, 7} {
		if err := os.WriteFile(filepath.Join(root.Dir, schemacopy.Name(root.Database, version)), []byte("older"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	requireOpens(t, root)
	copies := schemacopy.List(root.Database)
	if len(copies) != 2 || int(copies[0].Version) != SchemaVersion-1 || copies[1].Version != 7 {
		t.Fatalf("copies = %+v", copies)
	}
	footprint, err := InspectFootprint(t.Context(), root)
	if err != nil || footprint.Database == nil || len(footprint.Database.Backups) != 2 {
		t.Fatalf("footprint = %+v (%v)", footprint.Database, err)
	}
}

func TestANewerStoreNamesTheWayForwardAndBack(t *testing.T) {
	parallelStorageFixture(t)
	root := testRoot(t)
	previousStore(t, root)
	requireOpens(t, root)
	withStoreConn(t, root.Database, func(conn *sql.Conn) {
		execMigrationTest(t, conn, "INSERT INTO _migrations SELECT MAX(version)+1, 'future', 'now' FROM _migrations")
	})
	_, err := Open(t.Context(), root)
	message, ok := UpdateProblem(err)
	if !ok || !IsNewerSchema(err) {
		t.Fatalf("open = %v", err)
	}
	for _, want := range []string{"upgrade", filepath.Base(previousCopy(root)), "loses everything since, so only the user decides that", "storage --help"} {
		if !strings.Contains(message, want) {
			t.Errorf("message %q lacks %q", message, want)
		}
	}
	// An agent that reads the refusal must not find steps to follow.
	for _, step := range []string{"-wal", "-shm", "delete", "replace", "move", root.Dir} {
		if strings.Contains(message, step) {
			t.Errorf("message %q holds a step of the way back: %q", message, step)
		}
	}
	if err := os.Remove(previousCopy(root)); err != nil {
		t.Fatal(err)
	}
	_, err = Open(t.Context(), root)
	if message, _ := UpdateProblem(err); !strings.Contains(message, "upgrade") || strings.Contains(message, "A copy") {
		t.Errorf("without a copy: %q", message)
	}
}

func TestAHookNeitherCopiesNorMigrates(t *testing.T) {
	parallelStorageFixture(t)
	root := testRoot(t)
	previousStore(t, root)
	if store, err := OpenExistingCapture(t.Context(), root, 0); err == nil {
		_ = store.Close()
		t.Fatal("a hook opened a store of the version before")
	}
	if store, err := OpenHookFlusher(t.Context(), root); err == nil {
		_ = store.Close()
		t.Fatal("the hook worker opened a store of the version before")
	}
	if copies := schemacopy.List(root.Database); len(copies) != 0 {
		t.Fatalf("copies = %+v", copies)
	}
	requireStore(t, root.Database, SchemaVersion-1)
}
