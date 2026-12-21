package digesthistory

import (
	"database/sql"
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

// Once the history catalog is at schema v3, opening a writable store for
// RecordPolling must not start a redundant schema-creation write transaction.
func TestOpenHistorySkipsSchemaWriteWhenCurrent(t *testing.T) {
	ctx, root := t.Context(), t.TempDir()
	if err := RecordPolling(ctx, root, []string{"team/watch"}, "seat", "claude", "seed", 1000); err != nil {
		t.Fatal(err)
	}
	reader, err := Open(ctx, root, false)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	tx, err := reader.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM polling_events").Scan(&n); err != nil || n != 1 {
		t.Fatalf("reader seed count = %d, %v", n, err)
	}
	// A shared read lock blocks BEGIN IMMEDIATE with wait=0; openHistory must
	// still succeed because admitCatalog skips its write when user_version=3.
	writer, err := openHistory(ctx, root, true, 0)
	if err != nil {
		t.Fatalf("openHistory acquired a write lock on a current v3 catalog: %v", err)
	}
	_ = writer.Close()
}
