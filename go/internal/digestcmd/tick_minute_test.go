package digestcmd

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest/settings"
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

func TestDigestMinuteLowDoesNotAdvanceOrdinaryPacing(t *testing.T) {
	var stats tickDocument
	if err := json.Unmarshal([]byte(`{"observedAtMs":70000,"heldCount":2,"oldestHeldAgeMs":69000,
		"lowCount":1,"lowDeadlineMs":80000,"oldestNonLowAtMs":50000}`), &stats); err != nil {
		t.Fatal(err)
	}
	var config settings.TickSettings
	config.FlushCount = 2
	row, failure := digestObservation("worker", config, stats, receivingMode{kind: "batch", intervalMs: 60000})
	if failure != nil {
		t.Fatal(failure)
	}
	if when, ok := row.deadline(70000); !ok || when != 80000 || row.rule(70000) != "not_due" {
		t.Fatalf("low advanced ordinary deadline: %d %t", when, ok)
	}
	if when, ok := row.batchDeadline(80000); !ok || when != 110000 || row.rule(80000) != "interval_deadline" {
		t.Fatalf("low released ordinary batch: %d %t", when, ok)
	}
	row.mode.kind, row.autoMaxCount, row.autoMaxWaitMs = "auto", 2, 60000
	if row.rule(70000) != "auto_hold" || row.rule(110000) != "auto_cap" {
		t.Fatal("low changed the auto cap")
	}
	// Past its wait a low item goes to a busy member too.
	if row.rule(79999) != "auto_hold" || row.rule(80000) != "auto_cap" {
		t.Fatal("overdue low waits for idle")
	}
	row.heldCount, row.oldestNonLowAt = 1, nil
	if row.rule(79999) != "" || row.rule(80000) != "auto_cap" {
		t.Fatal("lone low did not respect its deadline")
	}
}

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
