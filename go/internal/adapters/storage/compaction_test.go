package storage

import (
	"database/sql"
	"fmt"
	"math"
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

func compactionFixture(t *testing.T) (home.Root, *sql.DB) {
	t.Helper()
	root := testRoot(t)
	seedCurrentStorage(t, root)
	db := openFootprintFixture(t, root.Database)
	_, err := db.ExecContext(t.Context(), `
		CREATE TABLE fixture(note TEXT, body BLOB);
		INSERT INTO fixture VALUES ('keep', zeroblob(10));
		WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<800)
		INSERT INTO fixture SELECT 'drop', zeroblob(4096) FROM n;
		DELETE FROM fixture WHERE note='drop';
		PRAGMA wal_checkpoint(TRUNCATE);
		UPDATE fixture SET body=zeroblob(20);`)
	if err != nil {
		t.Fatal(err)
	}
	return root, db
}

func compactionSnapshot(t *testing.T, root home.Root) func() {
	t.Helper()
	before := map[string][]byte{}
	for _, path := range []string{root.Database, root.Database + "-wal"} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		before[path] = data
	}
	return func() {
		t.Helper()
		for path, data := range before {
			assertFootprintFile(t, path, data)
		}
	}
}

func TestCompactDatabaseChecksSpaceAndKeepsRetainedRows(t *testing.T) {
	root, db := compactionFixture(t)
	plenty := func(string) (uint64, error) { return math.MaxUint64, nil }
	unchanged := compactionSnapshot(t, root)
	if _, err := db.ExecContext(t.Context(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	busy, err := compactDatabase(t.Context(), root, plenty)
	if err != nil || busy.Status != CompactionInUse {
		t.Fatalf("busy compaction = %+v, %v", busy, err)
	}
	unchanged()
	if _, err := db.ExecContext(t.Context(), "ROLLBACK"); err != nil {
		t.Fatal(err)
	}

	occupied, err := compactionOccupiedBytes(root.Database)
	if err != nil {
		t.Fatal(err)
	}
	needed := 2 * occupied
	short, err := compactDatabase(t.Context(), root, func(directory string) (uint64, error) {
		if directory != root.Dir {
			t.Fatalf("observed disk space under %q, want %q", directory, root.Dir)
		}
		return needed - 1, nil
	})
	if err != nil || short.Status != CompactionRefused ||
		short.Reason != fmt.Sprintf("compaction needs %d free bytes on the filesystem of %s and %d are available", needed, root.Dir, needed-1) {
		t.Fatalf("short-space compaction = %+v, %v", short, err)
	}
	unchanged()
	result, err := compactDatabase(t.Context(), root, func(string) (uint64, error) { return needed, nil })
	if err != nil || result.Status != CompactionCompacted || result.BytesBefore != occupied || result.BytesAfter*2 >= occupied {
		t.Fatalf("compacted = %+v, %v; previous occupancy %d", result, err, occupied)
	}
	assertCompactedFixture(t, db)
	again, err := compactDatabase(t.Context(), root, func(string) (uint64, error) {
		t.Fatal("incremental database should not need a space probe")
		return 0, nil
	})
	if err != nil || again.Status != CompactionCurrent {
		t.Fatalf("incremental database = %+v, %v", again, err)
	}
}

func TestTrialCompactionRefusalsPreserveDatabaseAndWAL(t *testing.T) {
	for _, refusal := range []string{"outdated schema", "linked sidecar", "bad backup"} {
		t.Run(refusal, func(t *testing.T) {
			root, db := compactionFixture(t)
			root.TrialNative = true
			var want string
			switch refusal {
			case "outdated schema":
				_, err := db.ExecContext(t.Context(), "DELETE FROM _migrations WHERE version=(SELECT max(version) FROM _migrations)")
				if err != nil {
					t.Fatal(err)
				}
				want = "requires schema version"
			case "linked sidecar":
				journal := root.Database + "-journal"
				if err := os.Symlink(root.Database, journal); err != nil {
					t.Fatal(err)
				}
				want = "sidecar is not a user-owned regular file"
			case "bad backup":
				backup := root.Database + ".pre-go-" + trialDay() + ".sqlite"
				if err := os.WriteFile(backup, []byte("unproved backup"), 0600); err != nil {
					t.Fatal(err)
				}
				want = "requires a daily SQLite backup"
				// An existing writer would make the immediate probe return
				// in-use. The backup refusal must be observed first.
				if _, err := db.ExecContext(t.Context(), "BEGIN IMMEDIATE"); err != nil {
					t.Fatal(err)
				}
				defer func() { _, _ = db.Exec("ROLLBACK") }()
			}
			unchanged := compactionSnapshot(t, root)
			_, err := compactDatabase(t.Context(), root, func(string) (uint64, error) { return math.MaxUint64, nil })
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("trial refusal = %v, want %q", err, want)
			}
			unchanged()
		})
	}
}

func TestTrialCompactionKeepsPreRewriteBackup(t *testing.T) {
	root, db := compactionFixture(t)
	root.TrialNative = true
	result, err := compactDatabase(t.Context(), root, func(string) (uint64, error) { return math.MaxUint64, nil })
	if err != nil || result.Status != CompactionCompacted {
		t.Fatalf("trial compaction = %+v, %v", result, err)
	}
	assertCompactedFixture(t, db)
	backup := openFootprintFixture(t, root.Database+".pre-go-"+trialDay()+".sqlite")
	before, err := readDatabasePages(backup.QueryRowContext(t.Context(), databasePagesQuery))
	if err != nil || before.AutoVacuum != AutoVacuumNone || before.FreePages == 0 {
		t.Fatalf("backup accounting = %+v, %v", before, err)
	}
	var kept string
	if err := backup.QueryRowContext(t.Context(), "SELECT note FROM fixture").Scan(&kept); err != nil || kept != "keep" {
		t.Fatalf("backup retained row = %q, %v", kept, err)
	}
}

func assertCompactedFixture(t *testing.T, db *sql.DB) {
	t.Helper()
	pages, err := readDatabasePages(db.QueryRowContext(t.Context(), databasePagesQuery))
	if err != nil || pages.AutoVacuum != AutoVacuumIncremental || pages.FreePages != 0 {
		t.Fatalf("compacted pages = %+v, %v", pages, err)
	}
	var note, integrity string
	if err := db.QueryRowContext(t.Context(), "SELECT note FROM fixture").Scan(&note); err != nil || note != "keep" {
		t.Fatalf("retained row = %q, %v", note, err)
	}
	if err := db.QueryRowContext(t.Context(), "PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("integrity = %q, %v", integrity, err)
	}
}
