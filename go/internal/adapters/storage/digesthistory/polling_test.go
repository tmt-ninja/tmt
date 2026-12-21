package digesthistory

import (
	"database/sql"
	"encoding/binary"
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

func TestOpenHistorySkipsRedundantDDLMigration(t *testing.T) {
	ctx, root := t.Context(), t.TempDir()
	if err := RecordPolling(ctx, root, []string{"team/watch"}, "seat", "claude", "first", 1000); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "digest", "history", "history.sqlite")
	changeCounter := func() uint32 {
		t.Helper()
		header, err := os.ReadFile(path)
		if err != nil || len(header) < 28 {
			t.Fatalf("read history header: len=%d err=%v", len(header), err)
		}
		return binary.BigEndian.Uint32(header[24:28])
	}
	before := changeCounter()
	for _, wait := range []time.Duration{writeWait, 0} {
		s, err := openHistory(ctx, root, true, wait)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if after := changeCounter(); after != before {
			t.Fatalf("openHistory(wait=%v) committed a redundant write: change counter %d -> %d", wait, before, after)
		}
	}
	// An older v3 catalog missing polling tables must still migrate on open.
	s, err := Open(ctx, root, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, "DROP TABLE polling_events; DROP TABLE polling_key"); err != nil {
		_ = s.Close()
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := RecordPolling(ctx, root, []string{"team/watch"}, "seat", "codex", "after-upgrade", 2000); err != nil {
		t.Fatal(err)
	}
	if n, err := PollingCount(ctx, root, "team/watch", "seat"); err != nil || n != 1 {
		t.Fatalf("polling count after v3 upgrade = %d, %v", n, err)
	}
}
