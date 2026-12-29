package storage

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

// One fixture write adds logWrite bytes of data, and less than twice that to
// the log. logBound is the limit plus one such write.
const (
	logWrite = 128 * 1024
	logBound = walLimit + 2*logWrite
)

func captureLogFixture(t *testing.T) home.Root {
	t.Helper()
	parallelStorageFixture(t)
	root := testRoot(t)
	store, err := Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(t.Context(), "CREATE TABLE log_fixture (id INTEGER PRIMARY KEY, data BLOB NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	return root
}

func logSize(t *testing.T, root home.Root) int64 {
	t.Helper()
	info, err := os.Stat(root.Database + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	return info.Size()
}

// captureRound opens, writes row id and closes, as one sample or hook does.
// Close must never report the log's state as an error.
func captureRound(t *testing.T, ctx context.Context, root home.Root, wait time.Duration, id int, during func()) error {
	t.Helper()
	store, err := OpenExistingCapture(ctx, root, wait)
	if err != nil || store == nil {
		t.Fatalf("open capture for row %d: %v, %v", id, store, err)
	}
	written := store.transact(ctx, false, func(r records) error {
		_, err := r.exec("INSERT INTO log_fixture (id,data) VALUES (?,zeroblob(?))", id, logWrite)
		if during != nil {
			during()
		}
		return err
	})
	if err := store.Close(); err != nil {
		t.Fatalf("close capture after row %d: %v", id, err)
	}
	return written
}

// growCaptureLog leaves rows 1 to n in a log over the limit, none of them
// copied to the database yet. It returns n.
func growCaptureLog(t *testing.T, root home.Root) int {
	t.Helper()
	db := openLogFixture(t, root)
	if _, err := db.ExecContext(t.Context(), "PRAGMA wal_autocheckpoint=0"); err != nil {
		t.Fatal(err)
	}
	id := 0
	for id == 0 || logSize(t, root) <= walLimit {
		id++
		if _, err := db.ExecContext(t.Context(), "INSERT INTO log_fixture (id,data) VALUES (?,zeroblob(?))", id, logWrite); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return id
}

func openLogFixture(t *testing.T, root home.Root) *sql.DB {
	t.Helper()
	db, err := openSQLite(root.Database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func requireLogRows(t *testing.T, root home.Root, want int) {
	t.Helper()
	var rows, last, bytes int
	if err := openLogFixture(t, root).QueryRowContext(t.Context(), "SELECT COUNT(*),MAX(id),SUM(LENGTH(data)) FROM log_fixture").
		Scan(&rows, &last, &bytes); err != nil || rows != want || last != want || bytes != want*logWrite {
		t.Fatalf("stored rows = %d, last %d, %d bytes, %v; want %d", rows, last, bytes, err, want)
	}
}

func requireLogBack(t *testing.T, root home.Root) {
	t.Helper()
	if size := logSize(t, root); size > walLimit {
		t.Fatalf("log after the next write = %d bytes, want at most %d", size, walLimit)
	}
}

func databaseBytes(t *testing.T, root home.Root) []byte {
	t.Helper()
	data, err := os.ReadFile(root.Database)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// #9784: with no other command, nothing else ever starts the log over.
func TestCaptureOpensAloneKeepTheLogBounded(t *testing.T) {
	for _, linked := range []bool{false, true} {
		name := "file"
		if linked {
			name = "link"
		}
		t.Run(name, func(t *testing.T) {
			target := captureLogFixture(t)
			root := target
			if linked {
				root = testRoot(t)
				if err := os.Mkdir(root.Dir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target.Database, root.Database); err != nil {
					t.Fatal(err)
				}
			}
			const rounds = 4 * logBound / logWrite
			var peak int64
			for id := 1; id <= rounds; id++ {
				if err := captureRound(t, t.Context(), root, 0, id, nil); err != nil {
					t.Fatalf("write row %d: %v", id, err)
				}
				size := logSize(t, target)
				if size > logBound {
					t.Fatalf("log after round %d = %d bytes, want at most %d", id, size, int64(logBound))
				}
				peak = max(peak, size)
			}
			if peak <= walLimit {
				t.Fatalf("largest log = %d bytes: the rounds never passed the limit of %d", peak, walLimit)
			}
			if _, err := os.Lstat(root.Database + "-wal"); linked && !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("a log lies beside the link: %v", err)
			}
			requireLogRows(t, target, rounds)
		})
	}
}

func TestCaptureLeavesABusyLogToALaterWrite(t *testing.T) {
	root := captureLogFixture(t)
	rows := growCaptureLog(t, root)
	other := openLogFixture(t, root)

	// A reader's snapshot. The writer may wait 30 s for a lock; the deadline
	// fails it if it waits for the reader.
	snapshot, err := other.BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer snapshot.Rollback()
	var seen int
	if err := snapshot.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM log_fixture").Scan(&seen); err != nil || seen != rows {
		t.Fatalf("snapshot rows = %d, %v; want %d", seen, err, rows)
	}
	bounded, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	for range 2 {
		before := logSize(t, root)
		rows++
		if err := captureRound(t, bounded, root, 30*time.Second, rows, nil); err != nil {
			t.Fatalf("write beside a reader: %v", err)
		}
		if after := logSize(t, root); after <= before {
			t.Fatalf("log beside a reader went from %d to %d bytes", before, after)
		}
	}
	if err := snapshot.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM log_fixture").Scan(&seen); err != nil || seen != rows-2 {
		t.Fatalf("snapshot rows after the writes = %d, %v; want %d", seen, err, rows-2)
	}
	if err := snapshot.Rollback(); err != nil {
		t.Fatal(err)
	}

	// Another writer. A write that may not wait is refused, as with a small
	// log, and its store still closes without an error.
	lock, err := other.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback()
	if _, err := lock.ExecContext(t.Context(), "INSERT INTO log_fixture (id,data) VALUES (?,zeroblob(?))", rows+1, logWrite); err != nil {
		t.Fatal(err)
	}
	if err := captureRound(t, t.Context(), root, 0, rows+2, nil); !isBusy(err) {
		t.Fatalf("zero-wait write beside a writer = %v, want busy", err)
	}
	if err := lock.Commit(); err != nil {
		t.Fatal(err)
	}
	rows += 2

	// The log is still whole inside the next write: only its commit shortens
	// the log, so no lock is taken that the write does not hold anyway.
	before, inside := logSize(t, root), int64(0)
	if err := captureRound(t, t.Context(), root, 0, rows, func() { inside = logSize(t, root) }); err != nil {
		t.Fatal(err)
	}
	if before <= walLimit || inside != before {
		t.Fatalf("log before the write = %d bytes, inside it %d", before, inside)
	}
	requireLogBack(t, root)
	requireLogRows(t, root, rows)
}

func TestCaptureNearItsDeadlineLeavesTheLog(t *testing.T) {
	root := captureLogFixture(t)
	growCaptureLog(t, root)
	store, err := OpenExistingCapture(t.Context(), root, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	conn, err := store.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	before := databaseBytes(t, root)
	near, cancel := context.WithTimeout(t.Context(), logRestartReserve-time.Millisecond)
	defer cancel()
	store.restartGrownLog(near, conn)
	if !bytes.Equal(databaseBytes(t, root), before) {
		t.Fatal("a write near its deadline copied the log first")
	}
	store.restartGrownLog(t.Context(), conn)
	if bytes.Equal(databaseBytes(t, root), before) {
		t.Fatal("a write with time left did not copy the log")
	}
}

func TestTrialCaptureRestartsTheLogOnlyAfterItsBackup(t *testing.T) {
	root := captureLogFixture(t)
	rows := growCaptureLog(t, root)
	root.TrialNative = true
	backup := trialBackupPath(root.Database)
	if err := os.WriteFile(backup, []byte("invalid backup"), 0o600); err != nil {
		t.Fatal(err)
	}
	before, size := databaseBytes(t, root), logSize(t, root)
	if err := captureRound(t, t.Context(), root, 0, rows+1, nil); err == nil {
		t.Fatal("trial write accepted an invalid backup")
	}
	if !bytes.Equal(databaseBytes(t, root), before) || logSize(t, root) != size {
		t.Fatal("trial store was checkpointed without its backup")
	}
	if err := os.Remove(backup); err != nil {
		t.Fatal(err)
	}
	if err := captureRound(t, t.Context(), root, 0, rows+1, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(backup); err != nil {
		t.Fatalf("trial backup: %v", err)
	}
	requireLogBack(t, root)
	requireLogRows(t, root, rows+1)
}
