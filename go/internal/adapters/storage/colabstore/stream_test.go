package colabstore

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func fixtureStore(t *testing.T) (*Store, func() *Store) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "space.db")
	open := func() *Store {
		t.Helper()
		dsn := url.URL{Scheme: "file", Path: path, RawQuery: "mode=rwc&_txlock=immediate&_pragma=foreign_keys(ON)"}
		db, err := sql.Open("sqlite", dsn.String())
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		s := &Store{db: db, now: func() time.Time { return time.UnixMilli(1234) }}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	s := open()
	steps, err := schemaSteps()
	if err != nil {
		t.Fatal(err)
	}
	for i, step := range steps {
		if _, err := s.db.ExecContext(t.Context(), step); err != nil {
			t.Fatalf("schema step %d: %v", i+1, err)
		}
	}
	if err := s.CreatePage(t.Context(), "page"); err != nil {
		t.Fatal(err)
	}
	return s, open
}

func fixtureEnvelope(seq uint64, ns Namespace) Envelope {
	var hash, prior [32]byte
	for i := range hash {
		hash[i] = byte(seq)
		prior[i] = byte(seq - 1)
	}
	return Envelope{
		Stream: Stream{Page: "page", Epoch: 1, ID: "device"}, Namespace: ns,
		Sequence: seq, Hash: hash, Previous: prior, Bytes: []byte("opaque-ciphertext"),
	}
}

func mustAppend(t *testing.T, s *Store, e Envelope, want Accepted) {
	t.Helper()
	if result, err := s.Append(t.Context(), e, false); err != nil || result != want {
		t.Fatalf("append sequence %d: %v, %v; want %v", e.Sequence, result, err, want)
	}
}

func mustCheckpoint(t *testing.T, s *Store, e Envelope, want Accepted) {
	t.Helper()
	if result, err := s.Checkpoint(t.Context(), e, nil); err != nil || result != want {
		t.Fatalf("checkpoint sequence %d: %v, %v; want %v", e.Sequence, result, err, want)
	}
}

func storedPayload(t *testing.T, s *Store, seq uint64) string {
	t.Helper()
	var raw []byte
	if err := s.db.QueryRowContext(t.Context(), "SELECT payload FROM receipts WHERE page='page' AND epoch='1' AND stream='device' AND seq=?",
		sequence(seq)).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestCheckpointWaitsForPairAndPreservesTailAndForkReceipts(t *testing.T) {
	s, open := fixtureStore(t)
	ctx := t.Context()
	mustAppend(t, s, fixtureEnvelope(1, Content), New)
	if _, err := s.Append(ctx, fixtureEnvelope(3, Content), false); !errors.Is(err, ErrGap) {
		t.Fatalf("append gap: %v", err)
	}
	mustAppend(t, s, fixtureEnvelope(2, Own), New)
	mustAppend(t, s, fixtureEnvelope(3, Content), New)
	cp := fixtureEnvelope(2, Content)
	cp.Previous, cp.Bytes, cp.Hash = cp.Hash, []byte("namespace-checkpoint"), [32]byte{8}
	mustCheckpoint(t, s, cp, New)
	mustCheckpoint(t, s, cp, Replay)
	if got := storedPayload(t, s, 1); got != "opaque-ciphertext" {
		t.Fatalf("unpaired checkpoint removed content: %q", got)
	}
	s = reopenFixture(t, s, open)
	if got := storedPayload(t, s, 2); got != "opaque-ciphertext" {
		t.Fatalf("unpaired checkpoint removed own payload: %q", got)
	}
	cp.Namespace, cp.Hash = Own, [32]byte{9}
	mustCheckpoint(t, s, cp, New)
	s = reopenFixture(t, s, open)
	for seq, want := range []string{"", "", "opaque-ciphertext"} {
		if got := storedPayload(t, s, uint64(seq+1)); got != want {
			t.Fatalf("payload %d = %q; want %q", seq+1, got, want)
		}
	}
	mustAppend(t, s, fixtureEnvelope(1, Content), Replay)
	fork := fixtureEnvelope(1, Content)
	fork.Bytes = []byte("fork")
	if _, err := s.Append(ctx, fork, false); !errors.Is(err, ErrConflict) {
		t.Fatalf("fork after pruning: %v", err)
	}
	s = reopenFixture(t, s, open)
	if _, err := s.Append(ctx, fixtureEnvelope(4, Content), false); !errors.Is(err, ErrConflict) {
		t.Fatalf("fork freeze did not survive reopening: %v", err)
	}
}

func reopenFixture(t *testing.T, s *Store, open func() *Store) *Store {
	t.Helper()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	return open()
}

func TestFailedCheckpointRollsBackPruneAndReceiptCapacityNeverEvicts(t *testing.T) {
	s, _ := fixtureStore(t)
	ctx := t.Context()
	mustAppend(t, s, fixtureEnvelope(1, Content), New)
	mustExec(t, ctx, s, `CREATE TRIGGER fail_prune BEFORE UPDATE OF payload ON receipts
		BEGIN SELECT RAISE(ABORT,'fixture failure'); END;`)
	cp := fixtureEnvelope(1, Content)
	cp.Previous, cp.Bytes, cp.Hash = cp.Hash, []byte("checkpoint"), [32]byte{8}
	if _, err := s.Checkpoint(ctx, cp, nil); err == nil {
		t.Fatal("accepted a failed prune")
	}
	if got := storedPayload(t, s, 1); got != "opaque-ciphertext" {
		t.Fatalf("failed checkpoint changed receipt: %q", got)
	}
	assertCount(t, s, "SELECT count(*) FROM checkpoints", 0)
	mustExec(t, ctx, s, `DROP TRIGGER fail_prune;
		WITH RECURSIVE counts(n) AS (SELECT 2 UNION ALL SELECT n+1 FROM counts WHERE n<100000)
		INSERT INTO receipts SELECT 'page','1','device',printf('%020d',n),'own',zeroblob(32),zeroblob(32),NULL FROM counts;`)
	full := fixtureEnvelope(100001, Own)
	full.Previous = [32]byte{}
	if _, err := s.Append(ctx, full, false); !errors.Is(err, ErrCapacity) {
		t.Fatalf("receipt capacity: %v", err)
	}
	assertCount(t, s, "SELECT count(*) FROM receipts", 100000)
	mustAppend(t, s, fixtureEnvelope(1, Content), Replay)
}

func mustExec(t *testing.T, ctx context.Context, s *Store, query string) {
	t.Helper()
	if _, err := s.db.ExecContext(ctx, query); err != nil {
		t.Fatal(err)
	}
}

func assertCount(t *testing.T, s *Store, query string, want int) {
	t.Helper()
	var count int
	if err := s.db.QueryRowContext(t.Context(), query).Scan(&count); err != nil || count != want {
		t.Fatalf("count = %d, %v; want %d", count, err, want)
	}
}
