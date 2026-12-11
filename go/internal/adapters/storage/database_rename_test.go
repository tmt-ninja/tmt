//go:build nativecompat

package storage

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestDatabaseRenameFoldsCommittedWALBeforeReplacingFormerName(t *testing.T) {
	root := testRoot(t)
	former := filepath.Join(root.Dir, formerDatabaseName)
	if err := os.MkdirAll(root.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := openSQLite(former)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(t.Context(), `
		PRAGMA journal_mode=WAL;
		CREATE TABLE fixture(note TEXT);
		PRAGMA wal_checkpoint(TRUNCATE);
		INSERT INTO fixture VALUES ('retained');`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(former)
	if err != nil {
		t.Fatal(err)
	}
	if wal, err := os.Stat(former + "-wal"); err != nil || wal.Size() == 0 {
		t.Fatalf("fixture lacks a committed WAL: %v, %v", wal, err)
	}
	result, err := RenameDatabase(t.Context(), root)
	if err != nil || result.Status != DatabaseRenamed {
		t.Fatalf("rename: %+v, %v", result, err)
	}
	target, err := os.Readlink(former)
	if err != nil || target != "tmt.db" {
		t.Fatalf("former link = %q, %v", target, err)
	}
	after, err := os.Lstat(root.Database)
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(before, after) {
		t.Fatalf("the current name does not preserve the database inode: %v, %v", after, err)
	}
	entries, err := os.ReadDir(root.Dir)
	if err != nil || len(entries) != 2 {
		t.Fatalf("rename left sidecars: %v, %v", entries, err)
	}
	current := openFootprintFixture(t, root.Database)
	var note, mode string
	if err := current.QueryRowContext(t.Context(), "SELECT note FROM fixture").Scan(&note); err != nil || note != "retained" {
		t.Fatalf("row after rename = %q, %v", note, err)
	}
	if err := current.QueryRowContext(t.Context(), "PRAGMA journal_mode").Scan(&mode); err != nil || mode != "delete" {
		t.Fatalf("mode after rename = %q, %v", mode, err)
	}
}

func TestTrialDatabaseRenameRefusesWithoutOpeningFormerStore(t *testing.T) {
	for _, partial := range []bool{false, true} {
		root := testRoot(t)
		root.TrialNative = true
		if err := os.MkdirAll(root.Dir, 0700); err != nil {
			t.Fatal(err)
		}
		former := filepath.Join(root.Dir, formerDatabaseName)
		image := []byte("the trial must refuse before asking SQLite to open this")
		for _, path := range []string{former, former + "-wal", former + "-shm"} {
			if err := os.WriteFile(path, image, 0600); err != nil {
				t.Fatal(err)
			}
		}
		if partial {
			if err := os.Link(former, root.Database); err != nil {
				t.Fatal(err)
			}
		}
		result, err := RenameDatabase(t.Context(), root)
		if err != nil || result.Status != DatabaseRenameRefused || result.Reason != trialRenameRefusal {
			t.Fatalf("trial rename = %+v, %v", result, err)
		}
		for _, path := range []string{former, former + "-wal", former + "-shm"} {
			assertFootprintFile(t, path, image)
		}
		old, err := os.Lstat(former)
		if err != nil || !old.Mode().IsRegular() {
			t.Fatalf("trial changed the former name: %v, %v", old, err)
		}
		newer, err := os.Lstat(root.Database)
		if partial {
			if err != nil || !os.SameFile(old, newer) {
				t.Fatalf("trial changed the interrupted hard link: %v, %v", newer, err)
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("trial created the current name: %v, %v", newer, err)
		}
		entries, err := os.ReadDir(root.Dir)
		want := 3
		if partial {
			want++
		}
		if err != nil || len(entries) != want {
			t.Fatalf("trial left extra files: %v, %v", entries, err)
		}
	}
}

func TestDatabaseRenameRollsBackOnlyTheLinkItCreated(t *testing.T) {
	for _, linked := range []bool{false, true} {
		root := testRoot(t)
		if err := os.MkdirAll(root.Dir, 0700); err != nil {
			t.Fatal(err)
		}
		former := filepath.Join(root.Dir, formerDatabaseName)
		db := openFootprintFixture(t, former)
		if _, err := db.ExecContext(t.Context(), "CREATE TABLE fixture(note TEXT)"); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		name := formerDatabaseName
		if linked {
			if err := os.Link(former, root.Database); err != nil {
				t.Fatal(err)
			}
			name = "tmt.db"
		}
		dir, err := os.OpenRoot(root.Dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = dir.Close() })
		refusal := errors.New("fixture replacement refused")
		_, err = renameFencedDatabase(t.Context(), dir, name, "tmt.db", linked, func(*os.Root, string) error {
			return refusal
		})
		if !errors.Is(err, refusal) {
			t.Fatal(err)
		}
		old, err := os.Lstat(former)
		if err != nil || !old.Mode().IsRegular() {
			t.Fatalf("lost former name: %v, %v", old, err)
		}
		newer, err := os.Lstat(root.Database)
		if linked {
			if err != nil || !os.SameFile(old, newer) {
				t.Fatalf("lost pre-existing link: %v, %v", newer, err)
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("new link survived rollback: %v, %v", newer, err)
		}
	}
}
