package digestcmd

import (
	"context"
	"slices"
	"testing"
	"time"
)

type testTickObserver struct {
	rows      []tickObservation
	deliver   func(string)
	postponed int
}

func (p *testTickObserver) observe(context.Context) ([]tickObservation, *operationError) {
	return p.rows, nil
}
func (p *testTickObserver) deliverIfCurrent(_ context.Context, id string) *operationError {
	p.deliver(id)
	return nil
}
func (p *testTickObserver) notDue(context.Context, tickObservation) { p.postponed++ }

func TestDigestMinutePostsWhenDueAndStopsAtParentBoundary(t *testing.T) {
	at := tickMoment{wall: 60_000}
	clock := minuteClock{
		now: func() tickMoment { return at },
		wait: func(_ context.Context, delay time.Duration) {
			at.wall += uint64(delay.Milliseconds())
			at.elapsed += uint64(delay.Milliseconds())
		},
	}
	oldest := at.wall
	var deliveries []uint64
	port := &testTickObserver{rows: []tickObservation{
		{id: "member", mode: receivingMode{kind: "batch", intervalMs: 20_000},
			heldCount: 1, oldestHeldAt: &oldest, flushCount: 10},
	}}
	port.deliver = func(id string) {
		if id != "member" {
			t.Fatalf("unexpected due identity %s", id)
		}
		deliveries = append(deliveries, at.wall)
		port.rows = nil
	}
	minute := newTickMinute(at, 85_000)
	if failure := runTickMinute(t.Context(), clock, minute, port); failure != nil {
		t.Fatal(failure)
	}
	if !slices.Equal(deliveries, []uint64{80_000}) || at.wall != 85_000 || port.postponed != 20 {
		t.Fatalf("deliveries=%v, wall=%d, postponed=%d", deliveries, at.wall, port.postponed)
	}
}

func TestDigestMinuteRollbackDoesNotOpenMoreDeliveryTime(t *testing.T) {
	at := tickMoment{wall: 119_500}
	calls := 0
	port := &testTickObserver{rows: []tickObservation{
		{id: "first", mode: receivingMode{kind: "batch", intervalMs: 20_000}, heldCount: 10, flushCount: 10},
		{id: "second", mode: receivingMode{kind: "batch", intervalMs: 20_000}, heldCount: 10, flushCount: 10},
	}, deliver: func(id string) {
		calls++
		if id != "first" {
			t.Fatalf("started %s after the elapsed bound", id)
		}
		at.wall -= 60_000
		at.elapsed += 600
	}}
	clock := minuteClock{now: func() tickMoment { return at }}
	if failure := runTickMinute(t.Context(), clock, newTickMinute(at, 180_000), port); failure != nil {
		t.Fatal(failure)
	}
	if calls != 1 {
		t.Fatalf("started %d deliveries after rollback", calls)
	}
}
