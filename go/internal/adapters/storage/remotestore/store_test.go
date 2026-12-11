package remotestore

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestServingRemoteStoreRetainsMachinePortAndLease(t *testing.T) {
	ctx := t.Context()
	root := filepath.Join(t.TempDir(), "a private root")
	if _, exists, err := StoppedPort(ctx, root); err != nil || exists {
		t.Fatalf("port of unused root = %t, %v", exists, err)
	}
	if _, err := os.Stat(root); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stopped lookup initialized a root: %v", err)
	}

	store, err := OpenServing(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if second, err := OpenServing(ctx, root); !errors.Is(err, errAlreadyRun) {
		if second != nil {
			_ = second.Close()
		}
		t.Fatalf("second opener error = %v", err)
	}
	if _, _, err := StoppedPort(ctx, root); !errors.Is(err, errAlreadyRun) {
		t.Fatalf("stopped port beside the live owner error = %v", err)
	}

	var mode string
	if err := store.db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil || mode != "delete" {
		t.Fatalf("journal mode = %q, %v", mode, err)
	}
	for _, pragma := range []struct {
		query string
		want  int
	}{{"PRAGMA synchronous", 2}, {"PRAGMA foreign_keys", 1}, {"PRAGMA busy_timeout", 5000}} {
		var value int
		if err := store.db.QueryRowContext(ctx, pragma.query).Scan(&value); err != nil || value != pragma.want {
			t.Fatalf("%s = %d, %v; want %d", pragma.query, value, err, pragma.want)
		}
	}
	directory := filepath.Join(root, "remote")
	for _, want := range []struct {
		path string
		mode fs.FileMode
	}{{directory, 0700}, {filepath.Join(directory, serveLeaseLeaf), 0600}, {filepath.Join(directory, storeLeaf), 0600}} {
		info, err := os.Stat(want.path)
		if err != nil || info.Mode().Perm() != want.mode {
			t.Fatalf("unexpected mode for %s: %v, %v", want.path, info, err)
		}
	}
	machine, err := store.Machine(ctx)
	if err != nil || !machineIDShape(machine.ID) || !routePrefixShape(machine.RoutePrefix) {
		t.Fatalf("machine = %+v, %v", machine, err)
	}
	if err := store.RememberPort(ctx, 0); !errors.Is(err, errPort) {
		t.Fatalf("remember unbound port = %v", err)
	}
	if err := store.RememberPort(ctx, 8765); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	entriesBefore, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	if port, exists, err := StoppedPort(ctx, root); port != 8765 || !exists || err != nil {
		t.Fatalf("stopped port = %d, %t, %v", port, exists, err)
	}
	entriesAfter, err := os.ReadDir(directory)
	if err != nil || len(entriesBefore) != 2 || len(entriesAfter) != 2 ||
		entriesBefore[0].Name() != entriesAfter[0].Name() || entriesBefore[1].Name() != entriesAfter[1].Name() {
		t.Fatalf("stopped port changed the store inventory: %v -> %v (%v)", entriesBefore, entriesAfter, err)
	}

	reopened, err := OpenServing(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := reopened.Close(); err != nil {
			t.Error(err)
		}
	})
	if got, err := reopened.Machine(ctx); got != machine || err != nil {
		t.Fatalf("reopened machine = %+v, %v; want %+v", got, err, machine)
	}
}

func TestRemoteStoreRefusesUnsafeStateAndMissingLease(t *testing.T) {
	for _, leaf := range []string{"remote", serveLeaseLeaf, storeLeaf} {
		t.Run(leaf, func(t *testing.T) {
			ctx := t.Context()
			root := filepath.Join(t.TempDir(), "root")
			directory := filepath.Join(root, "remote")
			target := t.TempDir()
			path, want := directory, errDirectory
			if leaf != "remote" {
				path, want = filepath.Join(directory, leaf), errFile
				if err := os.MkdirAll(directory, 0700); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Mkdir(root, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
			store, err := OpenServing(ctx, root)
			if store != nil {
				_ = store.Close()
			}
			if !errors.Is(err, want) {
				t.Fatalf("%s symlink: error = %v, want %v", leaf, err, want)
			}
			if entries, err := os.ReadDir(target); err != nil || len(entries) != 0 {
				t.Fatalf("symlink target changed: %v, %v", entries, err)
			}
		})
	}
	t.Run("no lease", func(t *testing.T) {
		root := t.TempDir()
		directory := filepath.Join(root, "remote")
		if err := os.Mkdir(directory, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(directory, storeLeaf), nil, 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := StoppedPort(t.Context(), root); !errors.Is(err, errNoLease) {
			t.Fatalf("stopped lookup = %v", err)
		}
		if _, err := os.Stat(filepath.Join(directory, serveLeaseLeaf)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("stopped lookup created a lease: %v", err)
		}
	})
}
