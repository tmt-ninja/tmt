package colabstore

import (
	"os"
	"path/filepath"
	"testing"
)

// What a command was told is stored has to be on the disk. SQLite promises that
// for its log with FULL and for a rollback journal with EXTRA alone, and on a
// Mac with fullfsync. The power-cut job proves it on Linux.
func TestEveryCommitWaitsForTheDisk(t *testing.T) {
	root := t.TempDir()
	s, err := Open(t.Context(), root, func(err error) { t.Error(err) })
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, want := range []string{"delete", "wal"} {
		var journal string
		if err := s.db.QueryRow("PRAGMA journal_mode").Scan(&journal); err != nil || journal != want {
			t.Fatal(journal, err)
		}
		for pragma, want := range map[string]int{"synchronous": 3, "fullfsync": 1, "checkpoint_fullfsync": 1, "foreign_keys": 1} {
			assertCount(t, s, "PRAGMA "+pragma, want)
		}
		if err := s.UseLog(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

// The log neither grows without end nor outlives the process that writes it,
// and others read what is committed while it is there.
func TestTheLogStaysSmallAndEndsWithTheStore(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "colab", databaseName)
	s, err := Open(t.Context(), root, func(err error) { t.Error(err) })
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.UseLog(t.Context()); err != nil {
		t.Fatal(err)
	}
	write := func(query string) {
		t.Helper()
		if _, err := s.db.ExecContext(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	write("CREATE TABLE filler(n INTEGER PRIMARY KEY, bytes BLOB)")
	write("INSERT INTO filler(bytes) VALUES(randomblob(20000000))")
	other, err := Read(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	for n := 1; n <= 20; n++ {
		write("INSERT INTO filler(bytes) VALUES(randomblob(200000))")
		assertCount(t, other, "SELECT count(*) FROM filler", n+1)
	}
	if info, err := os.Stat(path + "-wal"); err != nil || info.Size() > 2*maxLogBytes {
		t.Fatalf("the log has %d bytes, %v", info.Size(), err)
	}
	if err := other.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	alone := func() {
		t.Helper()
		if files, err := filepath.Glob(path + "*"); err != nil || len(files) != 1 {
			t.Fatal(files, err)
		}
	}
	alone()
	later, err := Read(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	assertCount(t, later, "SELECT count(*) FROM filler", 21)
	if err := later.Close(); err != nil {
		t.Fatal(err)
	}
	alone()
}
