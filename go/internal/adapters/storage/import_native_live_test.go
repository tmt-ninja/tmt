//go:build !nativecompat

package storage

import (
	"bufio"
	"database/sql"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

const (
	importWriterEnv     = "TMT_TEST_IMPORT_WRITER"
	importWriterPaceEnv = "TMT_TEST_IMPORT_WRITER_PACE"
)

// Native's hooks commit every second or two into a store of hundreds of MB,
// so an import of a live native always outlasts several commits. The writer
// is another process, as native is: SQLite's WAL locks are per process.
// Where the temporary volume clones files, a 64 MB store imports while the
// writer commits every few milliseconds. Where it cannot (ext4), a byte copy
// is slow, so the writer keeps native's pace, one commit a second, on the
// small fixture store.
func TestImportNativeCopiesAStoreItsLiveWriterKeepsCommitting(t *testing.T) {
	ctx := t.Context()
	source := importSourceRoot(t)
	path := filepath.Join(source, "tmt.db")
	clones := importVolumeClones(t)
	pace := time.Second
	if clones {
		padImportStore(t, path, 64<<20)
		pace = 5 * time.Millisecond
	}
	t.Logf("volume clones files: %t; the writer commits every %s", clones, pace)

	child := exec.Command(os.Args[0], "-test.run=^TestImportNativeLiveWriterChild$")
	child.Env = append(tmuxtest.GuardEnv(), "TMPDIR="+os.TempDir(), importWriterEnv+"="+path, importWriterPaceEnv+"="+pace.String(),
		"HOME="+t.TempDir(), home.EnvHome+"="+t.TempDir())
	stdin, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr strings.Builder
	child.Stderr = &stderr
	if err := clitest.Start(child); err != nil {
		t.Fatal(err)
	}
	var committed atomic.Int64
	ready := make(chan struct{})
	done := make(chan []string)
	go func() {
		var other []string
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			generation, ok := strings.CutPrefix(scanner.Text(), "committed ")
			value, err := strconv.ParseInt(generation, 10, 64)
			if !ok || err != nil {
				other = append(other, scanner.Text())
				continue
			}
			if committed.Swap(value) == 0 {
				close(ready)
			}
		}
		done <- other
	}()
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		_ = stdin.Close()
		other := <-done
		if err := child.Wait(); err != nil {
			t.Errorf("live writer: %v\n%s\n%s", err, strings.Join(other, "\n"), stderr.String())
		}
	}
	t.Cleanup(stop)
	select {
	case <-ready:
	case <-time.After(30 * time.Second):
		t.Fatalf("the live writer never committed: %s", stderr.String())
	}
	if names := importNames(t, source); !slices.Contains(names, "tmt.db-wal") || !slices.Contains(names, "tmt.db-shm") {
		t.Fatalf("fixture lacks a live WAL: %v", names)
	}
	names := importNames(t, source)

	start := committed.Load()
	dest := importDestination(t)
	result, err := ImportNativeStore(ctx, source, dest, false, importNow)
	if err != nil {
		t.Fatal(err)
	}
	during := committed.Load()
	// Before the writer exits: its own last close removes the WAL.
	if after := importNames(t, source); !slices.Equal(after, names) {
		t.Fatalf("the native root's files changed from %v to %v", names, after)
	}
	stop()
	t.Logf("the writer committed %d times during the import", during-start)
	if clones && during-start < 3 {
		t.Fatalf("the writer committed %d times during the import; the fixture must outlast several commits", during-start)
	}

	copied := rawImportDB(t, dest.Database)
	var name string
	var written, identities int64
	if err := copied.QueryRowContext(ctx, "SELECT name FROM identities WHERE id=?", bindingOwnerID).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if err := copied.QueryRowContext(ctx, "SELECT count(*) FROM identities WHERE id LIKE 'writer-%'").Scan(&written); err != nil {
		t.Fatal(err)
	}
	if err := copied.QueryRowContext(ctx, "SELECT count(*) FROM identities").Scan(&identities); err != nil {
		t.Fatal(err)
	}
	// One commit adds a row and names its generation: a torn copy breaks it.
	if name != fmt.Sprint("generation ", written) || written < start || written > during {
		t.Fatalf("copy holds %q with %d writer rows; the writer committed %d before and %d by the end of the import", name, written, start, during)
	}
	if result.Identities != identities {
		t.Fatalf("import counted %d identities, the copy holds %d", result.Identities, identities)
	}
}

// importVolumeClones reports whether the temporary volume, which holds both
// the native root and the tmt-go root, clones files.
func importVolumeClones(t *testing.T) bool {
	t.Helper()
	from, to := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(from, "probe"), []byte("probe"), 0o600); err != nil {
		t.Fatal(err)
	}
	fromDir, err := os.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	defer fromDir.Close()
	toDir, err := os.Open(to)
	if err != nil {
		t.Fatal(err)
	}
	defer toDir.Close()
	return sys.CloneFileAt(fromDir, "probe", toDir, "probe") == nil
}

// padImportStore grows the store past size with padding identities and
// folds them into the database file.
func padImportStore(t *testing.T, path string, size int64) {
	t.Helper()
	db := rawImportDB(t, path)
	ctx := t.Context()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	padding := strings.Repeat("p", 1000)
	for i := int64(0); i*1100 < size; i++ {
		if _, err := tx.ExecContext(ctx, `INSERT INTO identities (id, name, canonical_name, created_at, updated_at)
			VALUES (?, ?, ?, '2026-12-11T00:00:00Z', '2026-12-11T00:00:00Z')`,
			fmt.Sprint("pad-", i), padding, fmt.Sprint("pad-", i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Size() < size {
		t.Fatalf("padded store: %v", err)
	}
}

// TestImportNativeLiveWriterChild is the live native: one open connection
// that commits a row and its generation at the given pace and truncates
// the WAL between commits, as native's checkpoints do, until stdin closes.
func TestImportNativeLiveWriterChild(t *testing.T) {
	path := os.Getenv(importWriterEnv)
	if path == "" {
		return
	}
	clitest.RequireEnvironment(t, os.Environ())
	ctx := t.Context()
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=busy_timeout(0)"}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var mode string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal mode %q: %v", mode, err)
	}
	closed := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		close(closed)
	}()
	pace, err := time.ParseDuration(os.Getenv(importWriterPaceEnv))
	if err != nil {
		t.Fatal(err)
	}
	tick := time.NewTicker(pace)
	defer tick.Stop()
	for generation := 1; ; generation++ {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO identities (id, name, canonical_name, created_at, updated_at)
			VALUES (?, 'writer', ?, '2026-12-11T00:00:00Z', '2026-12-11T00:00:00Z')`,
			fmt.Sprint("writer-", generation), fmt.Sprint("writer-", generation)); err != nil {
			t.Fatal(errorsJoinRollback(err, tx))
		}
		if _, err := tx.ExecContext(ctx, "UPDATE identities SET name=? WHERE id=?", fmt.Sprint("generation ", generation), bindingOwnerID); err != nil {
			t.Fatal(errorsJoinRollback(err, tx))
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		fmt.Println("committed", generation)
		// Native truncates its WAL between commits; a reader holding a
		// snapshot makes this report busy, not fail.
		if _, err := db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
			t.Fatal(err)
		}
		select {
		case <-closed:
			return
		case <-tick.C:
		}
	}
}

func errorsJoinRollback(err error, tx *sql.Tx) error {
	if rollback := tx.Rollback(); rollback != nil {
		return fmt.Errorf("%w; rollback: %v", err, rollback)
	}
	return err
}
