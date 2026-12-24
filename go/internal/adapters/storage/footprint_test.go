package storage

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestInspectFootprintLeavesMissingHomeAbsent(t *testing.T) {
	root := testRoot(t)
	got, err := InspectFootprint(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	want := Footprint{
		DataRoot: root.Dir, DatabasePath: root.Database,
		NotesPath: filepath.Join(root.Dir, "notes"), ColabPath: filepath.Join(root.Dir, "colab", "space.db"),
	}
	if got != want {
		t.Fatalf("footprint = %+v, want %+v", got, want)
	}
	if _, err := os.Lstat(root.Dir); !os.IsNotExist(err) {
		t.Fatalf("absent home stat = %v", err)
	}
}

func TestInspectFootprintMeasuresStoresWithoutCreatingSidecars(t *testing.T) {
	root := testRoot(t)
	writeFootprintFixture(t, root.Dir, "notes/one/notes.md", "first")
	writeFootprintFixture(t, root.Dir, "notes/two/nested/notes.md", "second")
	writeFootprintFixture(t, root.Dir, "notes/two/nested/too-deep/notes.md", "excluded")
	writeFootprintFixture(t, root.Dir, "colab/space.db", "colab")
	writeFootprintFixture(t, root.Dir, "colab/space.db-wal", "wal")
	writeFootprintFixture(t, root.Dir, "colab/space.db.pre-v2.bak", "two")
	writeFootprintFixture(t, root.Dir, "colab/space.db.pre-v10.bak", "ten!")
	writeFootprintFixture(t, root.Dir, "colab/space.db.pre-vx.bak", "excluded")
	outsideNotes := t.TempDir()
	writeFootprintFixture(t, outsideNotes, "notes.md", "excluded")
	if err := os.Symlink(outsideNotes, filepath.Join(root.Dir, "notes/link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("space.db", filepath.Join(root.Dir, "colab/space.db.pre-v3.bak")); err != nil {
		t.Fatal(err)
	}
	db := openFootprintFixture(t, root.Database)
	if _, err := db.Exec("PRAGMA auto_vacuum=INCREMENTAL; CREATE TABLE fixture (data BLOB)"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(root.Database)
	if err != nil {
		t.Fatal(err)
	}
	got, err := InspectFootprint(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if got.Database == nil || got.Database.Pages == nil || got.Database.PageError != nil {
		t.Fatalf("database = %+v", got.Database)
	}
	database := got.Database
	pages := database.Pages
	if database.Bytes != uint64(len(before)) || database.WALBytes != 0 ||
		pages.PageSize*pages.PageCount != database.Bytes || pages.AutoVacuum != AutoVacuumIncremental || pages.FreeBytes() != 0 {
		t.Fatalf("database = %+v, pages = %+v", database, pages)
	}
	wantNotes := NotesFootprint{Path: filepath.Join(root.Dir, "notes"), Bytes: 11, Files: 2, Complete: true}
	if got.Notes == nil || *got.Notes != wantNotes {
		t.Fatalf("notes = %+v, want %+v", got.Notes, wantNotes)
	}
	wantColab := ColabFootprint{Path: filepath.Join(root.Dir, "colab/space.db"), Bytes: 5, WALBytes: 3,
		Backups: []StoreFile{
			{Path: filepath.Join(root.Dir, "colab/space.db.pre-v10.bak"), Bytes: 4},
			{Path: filepath.Join(root.Dir, "colab/space.db.pre-v2.bak"), Bytes: 3},
		},
	}
	if got.Colab == nil || !reflect.DeepEqual(*got.Colab, wantColab) {
		t.Fatalf("Colab = %+v, want %+v", got.Colab, wantColab)
	}
	assertFootprintFile(t, root.Database, before)
	for _, suffix := range []string{"-shm", "-wal", "-journal"} {
		if _, err := os.Lstat(root.Database + suffix); !os.IsNotExist(err) {
			t.Fatalf("sidecar %s stat = %v", suffix, err)
		}
	}
}

func TestInspectFootprintReadsAllNativeColabBackups(t *testing.T) {
	root := testRoot(t)
	writeFootprintFixture(t, root.Dir, "colab/space.db", "colab")
	dir := filepath.Join(root.Dir, "colab")
	count := footprintEntryLimit + 1
	backup := func(number int) string {
		return filepath.Join(dir, fmt.Sprintf("space.db.pre-v%d.bak", 10000+number))
	}
	for i := count - 1; i >= 0; i-- {
		if err := os.WriteFile(backup(i), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := InspectFootprint(t.Context(), root)
	if err != nil || got.Colab == nil || len(got.Colab.Backups) != count {
		t.Fatalf("Colab backup enumeration failed or truncated: %v", err)
	}
	for i, row := range got.Colab.Backups {
		if row.Path != backup(i) || row.Bytes != 1 {
			t.Fatalf("backup %d = %+v", i, row)
		}
	}
	assertFootprintFile(t, filepath.Join(dir, "space.db"), []byte("colab"))
	assertFootprintFile(t, backup(count-1), []byte("x"))
}

func TestInspectFootprintObservesCommittedWALPages(t *testing.T) {
	root := testRoot(t)
	if err := os.Mkdir(root.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	db := openFootprintFixture(t, root.Database)
	if _, err := db.Exec("PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; CREATE TABLE fixture (data BLOB); INSERT INTO fixture VALUES (zeroblob(32768))"); err != nil {
		t.Fatal(err)
	}
	disk, err := os.ReadFile(root.Database)
	if err != nil {
		t.Fatal(err)
	}
	wal, err := os.ReadFile(root.Database + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	writer, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback()
	if _, err := writer.ExecContext(t.Context(), "INSERT INTO fixture VALUES ('not yet committed')"); err != nil {
		t.Fatal(err)
	}
	got, err := InspectFootprint(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.Rollback(); err != nil {
		t.Fatal(err)
	}
	database := got.Database
	if database == nil || database.Pages == nil || database.PageError != nil ||
		database.Bytes != uint64(len(disk)) || database.WALBytes != uint64(len(wal)) || len(wal) == 0 ||
		database.Pages.PageCount*database.Pages.PageSize <= database.Bytes {
		t.Fatalf("committed WAL footprint = %+v", database)
	}
	assertFootprintFile(t, root.Database, disk)
	assertFootprintFile(t, root.Database+"-wal", wal)

	// Simulate a copied database with committed WAL pages but no SHM sidecar.
	copyRoot := testRoot(t)
	writeFootprintFixture(t, copyRoot.Dir, filepath.Base(copyRoot.Database), string(disk))
	writeFootprintFixture(t, copyRoot.Dir, filepath.Base(copyRoot.Database)+"-wal", string(wal))
	copyFootprint, err := InspectFootprint(t.Context(), copyRoot)
	if err != nil {
		t.Fatal(err)
	}
	copied := copyFootprint.Database
	if copied == nil || copied.Pages == nil || copied.PageError != nil ||
		*copied.Pages != *database.Pages || copied.Bytes != uint64(len(disk)) || copied.WALBytes != uint64(len(wal)) {
		t.Fatalf("database without SHM = %+v", copied)
	}
	if _, err := os.Lstat(copyRoot.Database + "-shm"); !os.IsNotExist(err) {
		t.Fatalf("WAL index stat = %v", err)
	}
	assertFootprintFile(t, copyRoot.Database, disk)
	assertFootprintFile(t, copyRoot.Database+"-wal", wal)
}

func TestInspectionRefusesUnindexedWALDrift(t *testing.T) {
	ctx := t.Context()
	source := testRoot(t)
	if err := os.Mkdir(source.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	db := openFootprintFixture(t, source.Database)
	if _, err := db.Exec("PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; CREATE TABLE fixture (value TEXT); INSERT INTO fixture VALUES ('WAL only')"); err != nil {
		t.Fatal(err)
	}
	disk, err := os.ReadFile(source.Database)
	if err != nil {
		t.Fatal(err)
	}
	wal, err := os.ReadFile(source.Database + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	for _, evidence := range []struct {
		name   string
		change func(path string) error
	}{
		{"WAL mtime", func(path string) error {
			st, err := os.Lstat(path + "-wal")
			if err != nil {
				return err
			}
			return os.Chtimes(path+"-wal", st.ModTime(), st.ModTime().Add(time.Second))
		}},
		{"SHM appearance", func(path string) error { return os.WriteFile(path+"-shm", nil, 0600) }},
	} {
		t.Run(evidence.name, func(t *testing.T) {
			root := testRoot(t)
			name := filepath.Base(root.Database)
			writeFootprintFixture(t, root.Dir, name, string(disk))
			writeFootprintFixture(t, root.Dir, name+"-wal", string(wal))
			base, err := os.OpenRoot(root.Dir)
			if err != nil {
				t.Fatal(err)
			}
			defer base.Close()
			err = withExistingSQLiteReadOnly(ctx, base, root.Database, 0, func(tx *sql.Tx) error {
				var value string
				err := tx.QueryRowContext(ctx, "SELECT value FROM fixture").Scan(&value)
				if err != nil || value != "WAL only" {
					t.Fatalf("WAL-only row = %q, %v", value, err)
				}
				return evidence.change(root.Database)
			})
			if !errors.Is(err, errInspectionWALChanged) {
				t.Fatalf("drifting read = %v", err)
			}
			assertFootprintFile(t, root.Database, disk)
			assertFootprintFile(t, root.Database+"-wal", wal)
		})
	}
}

func TestInspectFootprintPreservesSizeWhenPageAccountingUnavailable(t *testing.T) {
	root := testRoot(t)
	data := "not a SQLite database"
	writeFootprintFixture(t, root.Dir, filepath.Base(root.Database), data)
	got, err := InspectFootprint(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if got.Database == nil || got.Database.Pages != nil || got.Database.PageError == nil || got.Database.Bytes != uint64(len(data)) {
		t.Fatalf("database = %+v", got.Database)
	}
	assertFootprintFile(t, root.Database, []byte(data))
}

func TestWalkFootprintDirectoryDistinguishesExactLimitFromTruncated(t *testing.T) {
	path := t.TempDir()
	writeFootprintFixture(t, path, "a", "")
	writeFootprintFixture(t, path, "b", "")
	root, err := os.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, limit := range []int{1, 2} {
		remaining := limit
		var names []string
		complete, err := walkFootprintDirectory(t.Context(), root, ".", &remaining, func(entry fs.DirEntry) error {
			names = append(names, entry.Name())
			return nil
		})
		if err != nil || complete != (limit == 2) || len(names) != limit || remaining != 0 {
			t.Fatalf("limit %d: complete=%v names=%v remaining=%d err=%v", limit, complete, names, remaining, err)
		}
		if complete {
			slices.Sort(names)
			if !slices.Equal(names, []string{"a", "b"}) {
				t.Fatalf("entries = %v", names)
			}
		}
	}
}

func writeFootprintFixture(t *testing.T, root, name, contents string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
}

// Maps native compaction.rs::routine_reclaim_runs_only_after_the_switch_and_is_bounded.
func TestRoutineReclaimIsBoundedAndRequiresIncrementalMode(t *testing.T) {
	for _, mode := range []string{"NONE", "INCREMENTAL"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			db := openFootprintFixture(t, filepath.Join(t.TempDir(), "reclaim.db"))
			if _, err := db.ExecContext(ctx, `PRAGMA auto_vacuum=`+mode+`;
				CREATE TABLE fixture(id INTEGER PRIMARY KEY, data BLOB);
				WITH RECURSIVE rows(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM rows WHERE n<100)
				INSERT INTO fixture SELECT n,zeroblob(4096) FROM rows;
				DELETE FROM fixture WHERE id>1`); err != nil {
				t.Fatal(err)
			}
			freePages := func() int {
				t.Helper()
				var pages int
				if err := db.QueryRowContext(ctx, "PRAGMA freelist_count").Scan(&pages); err != nil {
					t.Fatal(err)
				}
				return pages
			}
			before := freePages()
			if before <= reclaimPageLimit {
				t.Fatalf("fixture free pages = %d", before)
			}
			if err := transactOn(ctx, db.BeginTx, false, reclaimFreePages); err != nil {
				t.Fatal(err)
			}
			want := before
			if mode == "INCREMENTAL" {
				want -= reclaimPageLimit
			}
			if after := freePages(); after != want {
				t.Fatalf("free pages after reclaim = %d, want %d from %d", after, want, before)
			}
			var kept, size int
			err := db.QueryRowContext(ctx, "SELECT id,length(data) FROM fixture").Scan(&kept, &size)
			if err != nil || kept != 1 || size != 4096 {
				t.Fatalf("retained page content = %d, %d, %v", kept, size, err)
			}
			var integrity string
			if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
				t.Fatalf("database integrity = %q, %v", integrity, err)
			}
		})
	}
}

func openFootprintFixture(t *testing.T, path string) *sql.DB {
	t.Helper()
	dsn := url.URL{Scheme: "file", Path: path}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func assertFootprintFile(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("file %s changed from %d bytes to %d bytes, read error %v", path, len(want), len(got), err)
	}
}
