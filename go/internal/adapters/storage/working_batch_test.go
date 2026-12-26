package storage

import (
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// A turn is found by when it was current, also after it is over.
func TestCaptureBatchSpans(t *testing.T) {
	ctx := t.Context()
	store, _, _ := seedRequestService(t)
	const identity = core.IdentityID("receiver")
	for _, row := range []struct {
		id   string
		from uint64
		to   any
	}{{"old", 10, 20}, {"first", 20, 40}, {"joined", 40, nil}} {
		if _, err := store.db.ExecContext(ctx, `INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,created_ms,closed_ms)
			VALUES(?,?,'b','claude','s',1,'x',?,?)`, row.id, identity, row.from, row.to); err != nil {
			t.Fatal(err)
		}
	}
	for since, want := range map[uint64][]string{30: {"first", "joined"}, 20: {"old", "first", "joined"}, 41: {"joined"}} {
		spans, err := store.CaptureBatchSpans(ctx, identity, since)
		var got []string
		for _, span := range spans {
			got = append(got, span.ID)
		}
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("from %d: %v %v, want %v", since, got, err, want)
		}
	}
	if spans, err := store.CaptureBatchSpans(ctx, core.IdentityID("33333333-3333-4333-8333-333333333333"), 0); err != nil || len(spans) != 0 {
		t.Errorf("another identity has %v %v", spans, err)
	}
}
