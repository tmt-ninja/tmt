package digesthistory

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPollingHistory(t *testing.T) {
	ctx, root := t.Context(), t.TempDir()
	record := func(id string) error {
		return RecordPolling(ctx, root, []string{"team/watch"}, "seat", "claude", id, 1000)
	}
	for _, id := range []string{"retry", "retry", "second"} {
		if err := record(id); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want int64) {
		t.Helper()
		n, err := PollingCount(ctx, root, "team/watch", "seat")
		if err != nil || n != want {
			t.Fatalf("got %d, want %d: %v", n, want, err)
		}
	}
	check(2)
	s, err := Open(ctx, root, true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var columns string
	if err := s.db.QueryRowContext(ctx, "SELECT group_concat(name) FROM pragma_table_info('polling_events')").Scan(&columns); err != nil || columns != "rule,matcher,seat,driver,decision,at_ms" {
		t.Fatalf("%s %v", columns, err)
	}
	err = s.write(ctx, func(_ *sql.Conn) error {
		start := time.Now()
		if record("busy") == nil || time.Since(start) > time.Second {
			t.Fatal("did not drop busy observation promptly")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	check(2)
	if err := s.write(ctx, func(c *sql.Conn) error { return prune(ctx, c, 1001, 256) }); err != nil {
		t.Fatal(err)
	}
	check(1)
	if err := s.Maintain(ctx, retention+1001); err != nil {
		t.Fatal(err)
	}
	check(0)
}

// A current store admits a writer without a schema transaction, so a
// polling observation spends its hook budget on one commit, not two.
func TestCurrentHistoryOpensWithoutWriting(t *testing.T) {
	ctx, root := t.Context(), t.TempDir()
	if err := RecordPolling(ctx, root, []string{"team/watch"}, "seat", "claude", "first", 1000); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "digest", "history", "history.sqlite")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, root, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Bytes 24-27 hold SQLite's file change counter.
	if !bytes.Equal(before, after) {
		t.Fatalf("opening a current store wrote it: change counter %x -> %x", before[24:28], after[24:28])
	}
}
