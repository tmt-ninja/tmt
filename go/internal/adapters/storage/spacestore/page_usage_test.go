package colabstore

import (
	"bytes"
	"database/sql"
	"errors"
	"log"
	"math/rand/v2"
	"strings"
	"testing"
)

func usageFixture(t *testing.T) (*Store, func() *Store) {
	t.Helper()
	s, open := fixtureStore(t)
	if err := addOptional(t.Context(), s.db, pageUsageSQL); err != nil {
		t.Fatal(err)
	}
	return s, open
}

func countersAndRows(t *testing.T, s *Store, page string) (stored, rows pageUsage) {
	t.Helper()
	tx, err := s.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if stored, err = storedUsage(t.Context(), tx, page); err != nil {
		t.Fatal(err)
	}
	if rows, err = s.recount(t.Context(), tx, page); err != nil {
		t.Fatal(err)
	}
	return stored, rows
}

// pair compacts the stream at seq in both namespaces.
func pair(t *testing.T, s *Store, seq uint64) {
	t.Helper()
	for i, ns := range []Namespace{Content, Own} {
		cp := fixtureEnvelope(seq, ns)
		cp.Previous, cp.Bytes, cp.Hash = cp.Hash, bytes.Repeat([]byte{'c'}, 5+int(seq)), [32]byte{byte(seq), byte(i), 8}
		mustCheckpoint(t, s, cp, New)
	}
}

// The counters follow every statement that adds, empties or removes a row, also
// the ones a release without them runs.
func TestCountersFollowEveryRow(t *testing.T) {
	s, _ := usageFixture(t)
	ctx := t.Context()
	random := rand.New(rand.NewPCG(8101, 1))
	for seq := uint64(1); seq <= 60; seq++ {
		e := fixtureEnvelope(seq, []Namespace{Content, Own}[random.IntN(2)])
		e.Bytes = bytes.Repeat([]byte{'x'}, 1+random.IntN(500))
		mustAppend(t, s, e, New)
		mustAppend(t, s, e, Replay)
		if random.IntN(8) == 0 {
			pair(t, s, seq)
		}
		if random.IntN(4) == 0 {
			mustExec(t, ctx, s, "INSERT INTO owner_operations(id,digest,outcome,publication_kind,space,page,original_epoch,original_stream) VALUES ('é"+sequence(seq)+"',zeroblob(32),'result','content','space','page','1','device')")
			mustExec(t, ctx, s, "INSERT INTO owner_operations(id,digest,outcome) VALUES ('m"+sequence(seq)+"',zeroblob(32),'not counted')")
		}
		if stored, rows := countersAndRows(t, s, "page"); stored != rows {
			t.Fatalf("after update %d: counters %+v, rows %+v", seq, stored, rows)
		}
	}
	for _, query := range []string{
		"UPDATE receipts SET payload=NULL WHERE seq<='00000000000000000050'",
		"UPDATE receipts SET payload='back' WHERE seq='00000000000000000003'",
		"DELETE FROM receipts WHERE seq<'00000000000000000010'",
		"UPDATE checkpoints SET payload=NULL",
		"DELETE FROM checkpoints WHERE namespace='own'",
		"DELETE FROM owner_operations WHERE id LIKE '%5'",
	} {
		mustExec(t, ctx, s, query)
		if stored, rows := countersAndRows(t, s, "page"); stored != rows {
			t.Errorf("%s: counters %+v, rows %+v", query, stored, rows)
		}
	}
}

// Wrong counters refuse no write and admit none: the first write of a process
// counts the rows, and says so when it has to correct them.
func TestWrongCountersAreCorrectedAndDecideNothing(t *testing.T) {
	var logged bytes.Buffer
	before := log.Writer()
	log.SetOutput(&logged)
	defer log.SetOutput(before)
	s, open := usageFixture(t)
	ctx := t.Context()
	mustAppend(t, s, fixtureEnvelope(1, Content), New)
	mustAppend(t, s, fixtureEnvelope(2, Content), New)

	mustExec(t, ctx, s, "UPDATE page_usage SET receipts=100000, receipt_bytes=-5")
	s = reopenFixture(t, s, open)
	mustAppend(t, s, fixtureEnvelope(3, Content), New)
	if stored, rows := countersAndRows(t, s, "page"); stored != rows {
		t.Errorf("not corrected: %+v, rows %+v", stored, rows)
	}
	if strings.Count(logged.String(), "corrected a page's counters") != 1 || strings.Contains(logged.String(), "opaque") {
		t.Errorf("logged %q", logged.String())
	}

	// The page is full, and the counters say it is empty.
	mustExec(t, ctx, s, "UPDATE receipts SET payload=zeroblob(67108864) WHERE seq='00000000000000000001'; UPDATE page_usage SET receipts=0, receipt_bytes=0")
	s = reopenFixture(t, s, open)
	if _, err := s.Append(ctx, fixtureEnvelope(4, Content), false); !errors.Is(err, ErrCapacity) {
		t.Fatalf("wrong counters admitted a write: %v", err)
	}
	// That write was rolled back, and the correction with it.
	if _, err := s.Append(ctx, fixtureEnvelope(4, Content), false); !errors.Is(err, ErrCapacity) {
		t.Fatalf("a correction that was rolled back is relied on: %v", err)
	}
	// A write that checks the limits twice sees its own correction.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.capacity(ctx, tx, "page", 0, 0); !errors.Is(err, ErrCapacity) {
			t.Fatal(err)
		}
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(ctx, fixtureEnvelope(4, Content), false); !errors.Is(err, ErrCapacity) {
		t.Fatalf("a correction that was rolled back is relied on after a second check: %v", err)
	}
	if err := s.Recount(ctx, "page"); err != nil {
		t.Fatal(err)
	}
	assertCount(t, s, "SELECT receipts FROM page_usage", 3)
}

// A page is loaded from its last cut on. Damage there is still found.
func TestALoadStartsAtTheCutAndFindsDamageThere(t *testing.T) {
	load := func(s *Store) (*PageStream, error) {
		tx, err := s.db.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		st := &PageStream{Checkpoints: map[Namespace]Envelope{}, Anchors: map[uint64]Envelope{}}
		return st, st.load(t.Context(), tx, Stream{Page: "page", ID: "device", Epoch: 1})
	}
	for _, c := range []struct {
		name, damage string
		want         error
	}{
		{"intact", "", nil},
		{"covered rows pruned long ago are gone", "DELETE FROM receipts WHERE seq<'00000000000000000008'", nil},
		{"a tail row without its text", "UPDATE receipts SET payload=NULL WHERE seq='00000000000000000012'", ErrInvalid},
		{"the last row without its text", "UPDATE receipts SET payload=NULL WHERE seq='00000000000000000013'", ErrInvalid},
		{"a missing tail row", "DELETE FROM receipts WHERE seq='00000000000000000012'", ErrGap},
		{"changed text", "UPDATE receipts SET payload='changed' WHERE seq='00000000000000000012'", ErrInvalid},
		{"a cut that names another update", "UPDATE receipts SET hash=zeroblob(32) WHERE seq='00000000000000000010'", ErrConflict},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _ := usageFixture(t)
			for seq := uint64(1); seq <= 13; seq++ {
				mustAppend(t, s, fixtureEnvelope(seq, Content), New)
				if seq == 5 || seq == 10 {
					pair(t, s, seq)
				}
			}
			if c.damage != "" {
				mustExec(t, t.Context(), s, c.damage)
			}
			st, err := load(s)
			if !errors.Is(err, c.want) {
				t.Fatalf("%v, want %v", err, c.want)
			}
			if c.want == nil && (len(st.Updates) != 3 || st.Last != 13 || st.Updates[0].Previous != fixtureEnvelope(10, Content).Hash || st.Checkpoints[Own].Sequence != 10) {
				t.Errorf("%d updates up to %d", len(st.Updates), st.Last)
			}
		})
	}
}

// Every statement on the way of a load or a commit finds its rows by index,
// however many covered ones a page keeps.
func TestCoveredRowsAreNotVisited(t *testing.T) {
	s, _ := usageFixture(t)
	for _, c := range []struct{ query, index string }{
		{"SELECT namespace,seq,hash,digest,payload FROM receipts WHERE page='p' AND epoch='1' AND stream='s' AND seq>='1' ORDER BY seq", "stream=? AND seq>?"},
		{"SELECT max(seq) FROM receipts WHERE page='p' AND epoch='1' AND stream='s' AND namespace='own'", "stream=? AND namespace=?"},
		{"UPDATE receipts SET payload=NULL WHERE " + strings.NewReplacer("?1", "'p'", "?2", "'1'", "?3", "'s'", "?4", "'9'", "?5", "1").Replace(receiptCandidates), "receipts_live"},
	} {
		rows, err := s.db.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+c.query)
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var a, b, n sql.NullInt64
			var detail string
			if err := rows.Scan(&a, &b, &n, &detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		rows.Close()
		if all := strings.Join(plan, "; "); !strings.Contains(all, c.index) || strings.Contains(all, "SCAN receipts") {
			t.Errorf("%s\n  %s", c.query, all)
		}
	}
}
