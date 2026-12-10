//go:build !nativecompat

package storage

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

var importNow = time.Date(2026, 12, 10, 4, 5, 6, 0, time.UTC)

// importSourceRoot builds a native-shaped root from a migrated store: two
// identities and two requests in tmt.db, the hook queue beside it, and
// files import-native must leave alone.
func importSourceRoot(t *testing.T) string {
	t.Helper()
	store := bindingFixture(t)
	seedDigestRequest(t, store, 1, false)
	seedDigestRequest(t, store, 2, true)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	built := filepath.Dir(store.path)
	source := filepath.Join(t.TempDir(), "native root")
	if err := os.Mkdir(source, 0o700); err != nil {
		t.Fatal(err)
	}
	for from, to := range map[string]string{filepath.Base(store.path): "tmt.db", hookQueueFilename: hookQueueFilename} {
		// Move the WAL with its database, then fold it in, so the native
		// root starts with no sidecars.
		for _, suffix := range []string{"", "-wal"} {
			err := os.Rename(filepath.Join(built, from+suffix), filepath.Join(source, to+suffix))
			if err != nil && (suffix == "" || !errors.Is(err, fs.ErrNotExist)) {
				t.Fatal(err)
			}
		}
		if err := os.Remove(filepath.Join(built, from+"-shm")); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		db := rawImportDB(t, filepath.Join(source, to))
		if _, err := db.ExecContext(t.Context(), "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if names := importNames(t, source); !slices.Equal(names, []string{hookQueueFilename, "tmt.db"}) {
		t.Fatalf("fixture native root holds %v", names)
	}
	if err := os.WriteFile(filepath.Join(source, "config.json"), []byte(`{"note":"native"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(source, "channels"), 0o700); err != nil {
		t.Fatal(err)
	}
	return source
}

func importDestination(t *testing.T) home.Root {
	t.Helper()
	root := testRoot(t)
	if _, err := os.Lstat(root.Dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("destination fixture exists: %v", err)
	}
	return root
}

type importEntry struct {
	mode  fs.FileMode
	size  int64
	mtime time.Time
	bytes string
}

func importListing(t *testing.T, dir string) map[string]importEntry {
	t.Helper()
	listing := map[string]importEntry{}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		relative, _ := filepath.Rel(dir, path)
		var digest string
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			digest = fmt.Sprintf("%x", sha256.Sum256(data))
		}
		listing[relative] = importEntry{info.Mode(), info.Size(), info.ModTime(), digest}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return listing
}

func importNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func rawImportDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path}).String())
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestImportNativeCopiesTheStoreAndHookQueueAndNothingElse(t *testing.T) {
	ctx := t.Context()
	source := importSourceRoot(t)
	before := importListing(t, source)
	dest := importDestination(t)

	result, err := ImportNativeStore(ctx, source, dest, false, importNow)
	if err != nil {
		t.Fatal(err)
	}
	if result.Identities != 2 || result.Requests != 2 || result.SchemaVersion != SchemaVersion || result.Replaced ||
		result.Store.Source != filepath.Join(source, "tmt.db") || result.Store.Destination != dest.Database ||
		result.HookQueue.Source != filepath.Join(source, hookQueueFilename) ||
		result.HookQueue.Destination != filepath.Join(dest.Dir, hookQueueFilename) ||
		result.Store.Kept != "" || result.HookQueue.Kept != "" {
		t.Fatalf("result = %+v", result)
	}
	if after := importListing(t, source); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("the native root changed:\nbefore %v\nafter  %v", before, after)
	}
	if names := importNames(t, dest.Dir); !slices.Equal(names, []string{hookQueueFilename, filepath.Base(dest.Database)}) {
		t.Fatalf("destination holds %v", names)
	}
	if info, err := os.Lstat(dest.Dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("destination root: %v, %v", info, err)
	}
	for _, file := range []ImportFile{result.Store, result.HookQueue} {
		info, err := os.Lstat(file.Destination)
		if err != nil || info.Mode().Perm() != 0o600 || info.Size() != file.Bytes || file.Bytes == 0 {
			t.Fatalf("%s: %v, %v, reported %d bytes", file.Destination, info, err, file.Bytes)
		}
	}

	// The ordinary Go openers admit both copies and read the native rows.
	store, err := Open(ctx, dest)
	if err != nil {
		t.Fatal(err)
	}
	var identities, requests int
	if err := store.db.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM identities),(SELECT count(*) FROM request_attempts)").
		Scan(&identities, &requests); err != nil || identities != 2 || requests != 2 {
		t.Fatalf("imported store reads %d identities, %d requests: %v", identities, requests, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	queue, err := OpenHookQueue(ctx, dest, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := queue.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestImportNativeReadsALiveWALWithoutCreatingFilesInTheNativeRoot(t *testing.T) {
	ctx := t.Context()
	source := importSourceRoot(t)
	writer := rawImportDB(t, filepath.Join(source, "tmt.db"))
	var mode string
	if err := writer.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal mode %q: %v", mode, err)
	}
	// A committed row still in the WAL, with the writer open (its -shm too).
	if _, err := writer.ExecContext(ctx, "UPDATE identities SET name='Alice WAL' WHERE id=?", bindingOwnerID); err != nil {
		t.Fatal(err)
	}
	if names := importNames(t, source); !slices.Contains(names, "tmt.db-wal") || !slices.Contains(names, "tmt.db-shm") {
		t.Fatalf("fixture lacks a live WAL: %v", names)
	}
	before := importListing(t, source)
	dest := importDestination(t)
	if _, err := ImportNativeStore(ctx, source, dest, false, importNow); err != nil {
		t.Fatal(err)
	}
	if after := importListing(t, source); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("the native root changed:\nbefore %v\nafter  %v", before, after)
	}
	copied := rawImportDB(t, dest.Database)
	var name string
	if err := copied.QueryRowContext(ctx, "SELECT name FROM identities WHERE id=?", bindingOwnerID).Scan(&name); err != nil || name != "Alice WAL" {
		t.Fatalf("copied name %q: %v", name, err)
	}
}

// Native opens its store with NO_CKPT_ON_CLOSE, so an exited native leaves
// its WAL and shared-memory index behind. Reading them must not touch them.
func TestImportNativeLeavesTheWALAnExitedNativeLeftUntouched(t *testing.T) {
	ctx := t.Context()
	source := importSourceRoot(t)
	core, err := openSQLite(filepath.Join(source, "tmt.db"))
	if err != nil {
		t.Fatal(err)
	}
	var mode string
	if err := core.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal mode %q: %v", mode, err)
	}
	if _, err := core.ExecContext(ctx, "UPDATE identities SET name='Alice left' WHERE id=?", bindingOwnerID); err != nil {
		t.Fatal(err)
	}
	if err := core.Close(); err != nil {
		t.Fatal(err)
	}
	if names := importNames(t, source); !slices.Contains(names, "tmt.db-wal") || !slices.Contains(names, "tmt.db-shm") {
		t.Fatalf("fixture lacks the WAL an exited native leaves: %v", names)
	}
	before := importListing(t, source)
	dest := importDestination(t)
	if _, err := ImportNativeStore(ctx, source, dest, false, importNow); err != nil {
		t.Fatal(err)
	}
	if after := importListing(t, source); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("the native root changed:\nbefore %v\nafter  %v", before, after)
	}
	var name string
	if err := rawImportDB(t, dest.Database).QueryRowContext(ctx, "SELECT name FROM identities WHERE id=?", bindingOwnerID).Scan(&name); err != nil || name != "Alice left" {
		t.Fatalf("copied name %q: %v", name, err)
	}
}

func TestImportNativeUsesTheFormerStoreNameOnlyWhenTheCurrentIsAbsent(t *testing.T) {
	ctx := t.Context()
	source := importSourceRoot(t)
	if err := os.Rename(filepath.Join(source, "tmt.db"), filepath.Join(source, home.FormerDatabaseName)); err != nil {
		t.Fatal(err)
	}
	result, err := ImportNativeStore(ctx, source, importDestination(t), false, importNow)
	if err != nil || result.Store.Source != filepath.Join(source, home.FormerDatabaseName) || result.Identities != 2 {
		t.Fatalf("result = %+v, %v", result, err)
	}
}

func TestImportNativeRefusesAnotherSchemaAndCreatesNothing(t *testing.T) {
	for _, test := range []struct {
		name, file, sql, want string
	}{
		{"older store", "tmt.db", "DELETE FROM _migrations WHERE version=(SELECT max(version) FROM _migrations)",
			fmt.Sprintf("the native store is at schema %d, older than this tmt-go's %d", SchemaVersion-1, SchemaVersion)},
		{"newer store", "tmt.db", fmt.Sprintf("INSERT INTO _migrations(version,name,applied_at) VALUES (%d,'future','1000')", SchemaVersion+1),
			fmt.Sprintf("the native store is at schema %d, newer than this tmt-go's %d", SchemaVersion+1, SchemaVersion)},
		{"newer hook queue", hookQueueFilename, fmt.Sprintf("PRAGMA user_version=%d", hookQueueVersion+1),
			fmt.Sprintf("the native hook queue is at schema %d, newer than this tmt-go's %d", hookQueueVersion+1, hookQueueVersion)},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			source := importSourceRoot(t)
			db := rawImportDB(t, filepath.Join(source, test.file))
			if _, err := db.ExecContext(ctx, test.sql); err != nil {
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			dest := importDestination(t)
			_, err := ImportNativeStore(ctx, source, dest, false, importNow)
			var schema *ImportSchemaError
			if !errors.As(err, &schema) || !strings.HasPrefix(err.Error(), test.want) ||
				!strings.Contains(err.Error(), "wait for the tmt-go release") {
				t.Fatalf("err = %v", err)
			}
			if names := importNames(t, dest.Dir); len(names) != 0 {
				t.Fatalf("a refused import left %v", names)
			}
		})
	}
}

func TestImportNativeRefusesALinkedOrMissingNativeFile(t *testing.T) {
	ctx := t.Context()
	source := importSourceRoot(t)
	elsewhere := filepath.Join(t.TempDir(), "elsewhere.db")
	if err := os.Rename(filepath.Join(source, "tmt.db"), elsewhere); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(source, "tmt.db")); err != nil {
		t.Fatal(err)
	}
	if _, err := ImportNativeStore(ctx, source, importDestination(t), false, importNow); err == nil ||
		err.Error() != "the native tmt.db must be a regular file you own" {
		t.Fatalf("linked store: %v", err)
	}
	if err := os.Remove(filepath.Join(source, "tmt.db")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(elsewhere, filepath.Join(source, "tmt.db")); err != nil {
		t.Fatal(err)
	}
	walElsewhere := filepath.Join(t.TempDir(), "elsewhere.db-wal")
	if err := os.WriteFile(walElsewhere, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(walElsewhere, filepath.Join(source, "tmt.db-wal")); err != nil {
		t.Fatal(err)
	}
	if _, err := ImportNativeStore(ctx, source, importDestination(t), false, importNow); err == nil ||
		err.Error() != "the native tmt.db-wal must be a regular file you own" {
		t.Fatalf("linked WAL: %v", err)
	}
	if err := os.Remove(filepath.Join(source, "tmt.db-wal")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(source, hookQueueFilename)); err != nil {
		t.Fatal(err)
	}
	if _, err := ImportNativeStore(ctx, source, importDestination(t), false, importNow); err == nil ||
		err.Error() != "the native root has no hook-writes.db" {
		t.Fatalf("missing hook queue: %v", err)
	}
}

func TestImportNativeReplacesOnlyWhenAskedAndKeepsTheFormerFiles(t *testing.T) {
	ctx := t.Context()
	dest := importDestination(t)
	former := testStorageAt(t, dest)
	if _, err := former.db.ExecContext(ctx, "CREATE TABLE go_marker(note TEXT); INSERT INTO go_marker VALUES ('former')"); err != nil {
		t.Fatal(err)
	}
	if err := former.Close(); err != nil {
		t.Fatal(err)
	}
	source := importSourceRoot(t)
	beforeNames := importNames(t, dest.Dir)
	if _, err := ImportNativeStore(ctx, source, dest, false, importNow); !errors.Is(err, ErrImportExists) {
		t.Fatalf("without replace: %v", err)
	}
	if names := importNames(t, dest.Dir); !slices.Equal(names, beforeNames) {
		t.Fatalf("a refused import changed the Go root: %v, was %v", names, beforeNames)
	}

	result, err := ImportNativeStore(ctx, source, dest, true, importNow)
	if err != nil {
		t.Fatal(err)
	}
	keptStore := dest.Database + ".before-import-20261210T040506Z.sqlite"
	keptQueue := filepath.Join(dest.Dir, hookQueueFilename+".before-import-20261210T040506Z.sqlite")
	if !result.Replaced || result.Store.Kept != keptStore || result.HookQueue.Kept != keptQueue || result.Identities != 2 {
		t.Fatalf("result = %+v", result)
	}
	want := []string{hookQueueFilename, filepath.Base(keptQueue), filepath.Base(dest.Database), filepath.Base(keptStore)}
	if names := importNames(t, dest.Dir); !slices.Equal(names, want) {
		t.Fatalf("destination holds %v, want %v", names, want)
	}
	var note string
	if err := rawImportDB(t, keptStore).QueryRowContext(ctx, "SELECT note FROM go_marker").Scan(&note); err != nil || note != "former" {
		t.Fatalf("kept store note %q: %v", note, err)
	}
	var marker int
	if err := rawImportDB(t, dest.Database).QueryRowContext(ctx,
		"SELECT count(*) FROM sqlite_master WHERE name='go_marker'").Scan(&marker); err != nil || marker != 0 {
		t.Fatalf("the new store kept the Go marker: %d, %v", marker, err)
	}
}

func TestImportNativeRefusesAGoStoreAnotherProcessHolds(t *testing.T) {
	ctx := t.Context()
	dest := importDestination(t)
	held := testStorageAt(t, dest) // open until the test ends
	var identities int
	if err := held.db.QueryRowContext(ctx, "SELECT count(*) FROM identities").Scan(&identities); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(dest.Database)
	if err != nil {
		t.Fatal(err)
	}
	source := importSourceRoot(t)
	if _, err := ImportNativeStore(ctx, source, dest, true, importNow); !errors.Is(err, ErrImportBusy) {
		t.Fatalf("held store: %v", err)
	}
	for _, name := range importNames(t, dest.Dir) {
		if strings.Contains(name, "before-import") || strings.Contains(name, ".tmp") {
			t.Fatalf("a refused import left %s", name)
		}
	}
	if after, err := os.ReadFile(dest.Database); err != nil || string(after) != string(before) {
		t.Fatalf("a refused import changed the held store: %v", err)
	}
}

// Native hooks write every few seconds: a read that sees the WAL move is
// retried from the start, and only a source that never settles refuses.
func TestImportNativeRetriesAReadTheNativeWALMovedUnder(t *testing.T) {
	for _, test := range []struct {
		name   string
		drifts int
	}{{"settles on the third read", 2}, {"never settles", 1 << 30}} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			source := importSourceRoot(t)
			writer := rawImportDB(t, filepath.Join(source, "tmt.db"))
			var mode string
			if err := writer.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&mode); err != nil || mode != "wal" {
				t.Fatalf("journal mode %q: %v", mode, err)
			}
			if _, err := writer.ExecContext(ctx, "UPDATE identities SET name='Alice 0' WHERE id=?", bindingOwnerID); err != nil {
				t.Fatal(err)
			}
			reads := 0
			importHook = func(phase, name string) {
				if phase != "copied" || name != "tmt.db" {
					return
				}
				reads++
				if reads <= test.drifts {
					if _, err := writer.ExecContext(ctx, "UPDATE identities SET name=? WHERE id=?", fmt.Sprint("Alice ", reads), bindingOwnerID); err != nil {
						t.Error(err)
					}
				}
			}
			t.Cleanup(func() { importHook = nil })
			dest := importDestination(t)
			result, err := ImportNativeStore(ctx, source, dest, false, importNow)
			if test.drifts > 2 {
				if err == nil || err.Error() != "the native tmt.db changed during each of 5 copies, as native commits; retry when native is quieter (a volume that cannot clone files copies them slowly)" || reads != 5 {
					t.Fatalf("never-settling import: %v after %d reads", err, reads)
				}
				if names := importNames(t, dest.Dir); len(names) != 0 {
					t.Fatalf("a refused import left %v", names)
				}
				return
			}
			if err != nil || reads != 3 || result.Identities != 2 {
				t.Fatalf("import: %+v, %v after %d reads", result, err, reads)
			}
			if names := importNames(t, dest.Dir); !slices.Equal(names, []string{hookQueueFilename, filepath.Base(dest.Database)}) {
				t.Fatalf("destination holds %v", names)
			}
			var name string
			if err := rawImportDB(t, dest.Database).QueryRowContext(ctx, "SELECT name FROM identities WHERE id=?", bindingOwnerID).Scan(&name); err != nil || name != "Alice 2" {
				t.Fatalf("copied name %q: %v", name, err)
			}
		})
	}
}

// A native that starts while no WAL exists creates one and commits: the
// copy taken before it must be repeated, not kept.
func TestImportNativeRepeatsACopyANativeStartingMovedUnder(t *testing.T) {
	ctx := t.Context()
	source := importSourceRoot(t)
	if names := importNames(t, source); slices.Contains(names, "tmt.db-wal") {
		t.Fatalf("fixture already has a WAL: %v", names)
	}
	reads := 0
	importHook = func(phase, name string) {
		if phase != "copied" || name != "tmt.db" {
			return
		}
		reads++
		if reads == 1 {
			writer := rawImportDB(t, filepath.Join(source, "tmt.db"))
			if _, err := writer.ExecContext(ctx, "PRAGMA journal_mode=WAL; UPDATE identities SET name='Alice started' WHERE id=?", bindingOwnerID); err != nil {
				t.Error(err)
			}
		}
	}
	t.Cleanup(func() { importHook = nil })
	dest := importDestination(t)
	if _, err := ImportNativeStore(ctx, source, dest, false, importNow); err != nil || reads != 2 {
		t.Fatalf("import after %d reads: %v", reads, err)
	}
	if names := importNames(t, dest.Dir); !slices.Equal(names, []string{hookQueueFilename, filepath.Base(dest.Database)}) {
		t.Fatalf("destination holds %v", names)
	}
	var name string
	if err := rawImportDB(t, dest.Database).QueryRowContext(ctx, "SELECT name FROM identities WHERE id=?", bindingOwnerID).Scan(&name); err != nil || name != "Alice started" {
		t.Fatalf("copied name %q: %v", name, err)
	}
}

// importAttempts counts the copies of tmt.db and runs act at each phase.
func importAttempts(t *testing.T, act func(phase string, attempt int)) *int {
	t.Helper()
	attempts := 0
	importHook = func(phase, name string) {
		if name != "tmt.db" {
			return
		}
		if phase == "observed" {
			attempts++
		}
		if act != nil {
			act(phase, attempts)
		}
	}
	t.Cleanup(func() { importHook = nil })
	return &attempts
}

func importedName(t *testing.T, dest home.Root) string {
	t.Helper()
	var name string
	if err := rawImportDB(t, dest.Database).QueryRowContext(t.Context(), "SELECT name FROM identities WHERE id=?", bindingOwnerID).Scan(&name); err != nil {
		t.Fatal(err)
	}
	return name
}

// A store swapped for another file during the copy and put back keeps its
// inode, but the renames move its change time.
func TestImportNativeRepeatsACopyWhoseStoreWasSwappedAndRestored(t *testing.T) {
	source := importSourceRoot(t)
	path := filepath.Join(source, "tmt.db")
	attempts := importAttempts(t, func(phase string, attempt int) {
		if phase != "opened" || attempt != 1 {
			return
		}
		for _, step := range []func() error{
			func() error { return os.Rename(path, path+".aside") },
			func() error { return os.WriteFile(path, []byte("not native's"), 0o600) },
			func() error { return os.Rename(path+".aside", path) },
		} {
			if err := step(); err != nil {
				t.Error(err)
			}
		}
	})
	dest := importDestination(t)
	if _, err := ImportNativeStore(t.Context(), source, dest, false, importNow); err != nil || *attempts != 2 {
		t.Fatalf("import after %d copies: %v", *attempts, err)
	}
}

// Where timestamps are too coarse to show a rewrite, a WAL reset still
// moves the header's salts and checkpoint sequence.
func TestImportNativeRepeatsACopyWhoseWALHeaderMovedUnderEqualStamps(t *testing.T) {
	ctx := t.Context()
	source := importSourceRoot(t)
	writer := rawImportDB(t, filepath.Join(source, "tmt.db"))
	if _, err := writer.ExecContext(ctx, "PRAGMA journal_mode=WAL; UPDATE identities SET name='Alice WAL' WHERE id=?", bindingOwnerID); err != nil {
		t.Fatal(err)
	}
	importSameStamps = func(a, b sys.FileFingerprint) bool { return a.Size == b.Size }
	t.Cleanup(func() { importSameStamps = func(a, b sys.FileFingerprint) bool { return a == b } })
	wal := filepath.Join(source, "tmt.db-wal")
	original, err := os.ReadFile(wal)
	if err != nil || len(original) < 32 {
		t.Fatalf("WAL fixture: %d bytes, %v", len(original), err)
	}
	salt := func(header []byte) {
		file, err := os.OpenFile(wal, os.O_WRONLY, 0)
		if err == nil {
			_, err = file.WriteAt(header, 16)
			err = errors.Join(err, file.Close())
		}
		if err != nil {
			t.Error(err)
		}
	}
	attempts := importAttempts(t, func(phase string, attempt int) {
		switch {
		case phase == "opened" && attempt == 1:
			salt([]byte{^original[16], ^original[17], ^original[18], ^original[19], 0, 0, 0, 0})
		case phase == "observed" && attempt == 2:
			salt(original[16:24])
		}
	})
	dest := importDestination(t)
	if _, err := ImportNativeStore(ctx, source, dest, false, importNow); err != nil || *attempts != 2 {
		t.Fatalf("import after %d copies: %v", *attempts, err)
	}
	if name := importedName(t, dest); name != "Alice WAL" {
		t.Fatalf("copied name %q", name)
	}
}

func TestImportNativeRefusesAStagedCopyThatBecameALink(t *testing.T) {
	source := importSourceRoot(t)
	before := importListing(t, source)
	dest := importDestination(t)
	importHook = func(phase, name string) {
		if phase != "staged" || name != "tmt.db" {
			return
		}
		leaves, err := filepath.Glob(filepath.Join(dest.Dir, ".tmt.db.import-*.d", "tmt.db"))
		if err != nil || len(leaves) != 1 {
			t.Errorf("staged leaf: %v, %v", leaves, err)
			return
		}
		if err := errors.Join(os.Remove(leaves[0]), os.Symlink(filepath.Join(source, "config.json"), leaves[0])); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { importHook = nil })
	if _, err := ImportNativeStore(t.Context(), source, dest, false, importNow); err == nil ||
		err.Error() != "could not copy the native tmt.db: the staged copy of tmt.db is not a regular file" {
		t.Fatalf("linked staged copy: %v", err)
	}
	if names := importNames(t, dest.Dir); len(names) != 0 {
		t.Fatalf("a refused import left %v", names)
	}
	if after := importListing(t, source); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("the native root changed:\nbefore %v\nafter  %v", before, after)
	}
}

func TestImportNativeNeverCopiesARollbackJournal(t *testing.T) {
	source := importSourceRoot(t)
	if err := os.WriteFile(filepath.Join(source, "tmt.db-journal"), []byte("journal"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := importListing(t, source)
	dest := importDestination(t)
	attempts := importAttempts(t, nil)
	_, err := ImportNativeStore(t.Context(), source, dest, false, importNow)
	if err == nil || err.Error() != "the native tmt.db had a rollback journal (tmt.db-journal) beside it during each of 5 copies; native keeps its stores in WAL mode, so native is mid-transaction outside it or the journal is not native's; retry when native tmt is idle" {
		t.Fatalf("journal beside the store: %v", err)
	}
	if *attempts != 0 {
		t.Fatalf("a copy with a journal beside it reached %d observations", *attempts)
	}
	if names := importNames(t, dest.Dir); len(names) != 0 {
		t.Fatalf("a refused import left %v", names)
	}
	if after := importListing(t, source); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("the native root changed:\nbefore %v\nafter  %v", before, after)
	}
}

func TestImportNativeRefusesOverlappingRootsBeforeAnyWrite(t *testing.T) {
	source := importSourceRoot(t)
	before := importListing(t, source)
	for _, dir := range []string{source, filepath.Join(source, "tmt-go"), filepath.Join(source, "..go"), filepath.Dir(source)} {
		root := home.Root{Dir: dir, Database: home.DatabaseIn(dir), Config: filepath.Join(dir, "config.json")}
		if _, err := ImportNativeStore(t.Context(), source, root, true, importNow); err == nil ||
			err.Error() != "the native root and the tmt-go root must not contain each other" {
			t.Fatalf("tmt-go root %s: %v", dir, err)
		}
	}
	if after := importListing(t, source); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("the native root changed:\nbefore %v\nafter  %v", before, after)
	}
}

func TestImportNativeRefusesToReplaceAGoFileLinkedToTheNativeStore(t *testing.T) {
	ctx := t.Context()
	source := importSourceRoot(t)
	dest := importDestination(t)
	if _, err := ImportNativeStore(ctx, source, dest, false, importNow); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Remove(dest.Database), os.Link(filepath.Join(source, "tmt.db"), dest.Database)); err != nil {
		t.Fatal(err)
	}
	before := importListing(t, source)
	if _, err := ImportNativeStore(ctx, source, dest, true, importNow); err == nil ||
		err.Error() != "tmt-go.db in the tmt-go root is the native tmt.db under another name; refusing to replace it" {
		t.Fatalf("hard-linked Go store: %v", err)
	}
	if after := importListing(t, source); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("the native root changed:\nbefore %v\nafter  %v", before, after)
	}
}
