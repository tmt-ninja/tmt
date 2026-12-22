package digesthistory

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const rowsUpTo = "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<?) "

func count(t *testing.T, s *Store, query string) (n int) {
	t.Helper()
	if err := s.db.QueryRow(query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func exec(t *testing.T, s *Store, query string, args ...any) {
	t.Helper()
	if _, err := s.db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

// The statements 5.0.0-alpha.899 writes usage and polling rows with, and the
// admission check it runs before deciding whether to write the schema.
const (
	oldUsageRows   = rowsUpTo + "INSERT INTO usage_minutes SELECT ?, ?+i*60000, i%7, 'claude-model-id' FROM n"
	oldPollingRows = rowsUpTo + "INSERT INTO polling_events(rule,matcher,seat,driver,decision,at_ms) SELECT 'team/poll','polling',?,'claude','would_block',i FROM n"
	oldTableCheck  = "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name IN ('timer_runs','polling_key','polling_events')"
)

func TestFullStoreDrainsRetiredRowsAndKeepsEvidence(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// A store at the old 24 MiB budget, almost all of it per-minute usage.
	const usage, events, decisions = 170_000, 6000, 10_000
	exec(t, s, oldUsageRows, usage, testMember, 0)
	exec(t, s, oldPollingRows, 100, testMember)
	exec(t, s, rowsUpTo+"INSERT INTO events SELECT ?, printf('%036d',i), i, i*60000, i*60000, 1, 1, 1, NULL, 'm', NULL, printf('%.*c',500,'x') FROM n", events, testMember)
	exec(t, s, rowsUpTo+"INSERT INTO decisions(at_ms,identity_id,flush_count,rule,held) SELECT i*60000, ?, 10, 'auto_cap', 1 FROM n", decisions, testMember)
	if size := count(t, s, "SELECT page_count*page_size FROM pragma_page_count, pragma_page_size"); size < 24*1024*1024 {
		t.Fatalf("fixture is only %d bytes", size)
	}
	now := uint64(decisions * 60000)
	var longest time.Duration
	for pass := 0; count(t, s, "SELECT COUNT(*) FROM usage_minutes") > 0; pass++ {
		if pass > usage/retiredBatch+1 {
			t.Fatal("retired rows are not draining")
		}
		// An old process keeps writing while the new one drains.
		if pass < 3 {
			exec(t, s, oldUsageRows, 25, testMember, 1_000_000_000+pass*25*60000)
			exec(t, s, oldPollingRows, 5, testMember)
		}
		started := time.Now()
		if err := s.Maintain(ctx, now); err != nil {
			t.Fatal(err)
		}
		longest = max(longest, time.Since(started))
	}
	t.Logf("longest drain pass of a full store: %v", longest)
	if longest > writeWait {
		t.Fatalf("one pass held the write lock for %v", longest)
	}
	if got := count(t, s, "SELECT COUNT(*) FROM events"); got != events {
		t.Fatalf("events = %d", got)
	}
	if got := count(t, s, "SELECT COUNT(*) FROM decisions"); got != decisions {
		t.Fatalf("decisions = %d", got)
	}
	if got := count(t, s, "SELECT COUNT(*) FROM polling_events"); got != 0 {
		t.Fatalf("polling rows = %d", got)
	}
	// The old binary writes no schema on open, and its timer claim still works.
	if got := count(t, s, oldTableCheck); got != 3 {
		t.Fatalf("old admission check = %d", got)
	}
	if got := count(t, s, "PRAGMA user_version"); got != 3 {
		t.Fatalf("version = %d", got)
	}
}

func TestPruningStartsBeforeTheFileLimit(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// Wide keys and tiny inputs: far below the raw total, yet past the page budget.
	used := "SELECT page_count-freelist_count FROM pragma_page_count, pragma_freelist_count"
	var rows int
	for count(t, s, used) <= pageBudget {
		exec(t, s, rowsUpTo+"INSERT INTO events SELECT ?, printf('%01800d',?+i), i, i, ?+i, 1, 1, 1, NULL, 'm', NULL, '{}' FROM n", 100, testMember, rows, rows)
		rows += 100
	}
	if err := s.Maintain(ctx, uint64(rows)); err != nil {
		t.Fatal(err)
	}
	if got := count(t, s, used); got > pageBudget {
		t.Fatalf("still %d pages after pruning", got)
	}
	if got := count(t, s, "SELECT COUNT(*) FROM events"); got < rows/2 || got == rows {
		t.Fatalf("kept %d events", got)
	}
	d := Decision{AtMs: uint64(rows), Identity: testMember, FlushCount: 10, Rule: "auto_cap", HeldCount: 1, OldestHeldAgeMs: new(uint64(1)), Outcome: new("delivered")}
	if err := s.RecordDecision(context.Background(), d); err != nil {
		t.Fatalf("write after pruning: %v", err)
	}
}

func TestOpenHistorySkipsRedundantDDLMigration(t *testing.T) {
	ctx, root := t.Context(), t.TempDir()
	s, err := Open(ctx, root, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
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
}
