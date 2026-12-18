package digestcmd

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/digesthistory"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

func TestDigestClockRecordsStalledIdleReasonBeforeNextIndependentDelivery(t *testing.T) {
	const id = "10000000-0000-4000-8000-000000000001"
	ctx := t.Context()
	root := t.TempDir()
	history, err := digesthistory.Open(ctx, root, true)
	if err != nil {
		t.Fatal(err)
	}
	defer history.Close()
	start := uint64(time.Now().Add(-9 * time.Hour).Truncate(time.Minute).UnixMilli())
	at := tickMoment{wall: start}
	clock := minuteClock{now: func() tickMoment { return at }}
	stalled := true
	marked := false
	var offers []string
	client := coreClient{program: "/fake-core", run: func(spec invoke.Request, _ func() bool) (*invoke.Output, *invoke.Error) {
		reply := func(s string) (*invoke.Output, *invoke.Error) { return &invoke.Output{Stdout: []byte(s)}, nil }
		if spec.Args[0] == "identity" {
			return reply(`{"identities":[]}`)
		}
		var req struct {
			Operation string
			Input     struct{ IdentityID string }
		}
		if err := json.Unmarshal(spec.Input, &req); err != nil {
			t.Fatal(err)
		}
		switch req.Operation {
		case "digest.stats.show":
			return reply(`{"stats":[{"identityId":"` + id + `","dueCount":0}]}`)
		case "storage.root":
			return reply(fmt.Sprintf(`{"dataRoot":%q}`, root))
		case "digest.checklist.history":
			return reply(fmt.Sprintf(`{"identityId":%q,"observedAtMs":%d,"throughSequence":0,"deliveredDigests":0,"checklists":[]}`, id, at.wall))
		case "consumption.history":
			return reply(`{"asOfMs":0,"throughMs":0,"retainedFromMs":0,"resolutionMs":5000,"identities":[{"id":"` + id + `","found":false}]}`)
		case "digest.checklist.dueNow":
			if req.Input.IdentityID != id {
				t.Fatal("wrong identity")
			}
			marked = true
			return reply(`{"heldCount":1,"throughSequence":2}`)
		case "digest.checklist.flush":
			if !marked || req.Input.IdentityID != id {
				t.Fatal("missing due watermark")
			}
			marked = false
			state, reason := "delivered", ""
			if stalled {
				state = "nothing_due"
				if at.wall-start >= 120000 {
					state, reason, stalled = "uncertain", "stale_idle_claim", false
				}
			}
			offers = append(offers, state)
			return reply(fmt.Sprintf(`{"identityId":%q,"state":%q,"reason":%q}`, id, state, reason))
		default:
			t.Fatalf("unexpected %s", req.Operation)
			return nil, nil
		}
	}}
	row := tickObservation{id: id, mode: receivingMode{kind: "auto"}, oldestHeldAt: &start, heldCount: 1, autoMaxCount: 1, autoMaxWaitMs: 60000}
	for _, offset := range []uint64{0, 60000, 8 * 60 * minuteMillis, 8*60*minuteMillis + 60000} {
		at.wall = start + offset
		port := tickObserver{core: client, clock: clock, minute: newTickMinute(at, at.wall+minuteMillis), offers: map[string]offeredBacklog{}, failed: map[string]bool{}, decided: map[string]decisionKey{}, history: history}
		if offset == 60000 {
			row.heldCount = 23
		}
		if !stalled {
			row.heldCount = 22
			row.oldestHeldAt = new(start + 1000)
		}
		port.offer(ctx, row)
		if offset == 8*60*minuteMillis {
			if !port.failed[id] || port.finish() == nil {
				t.Fatal("uncertainty hidden")
			}
			at.wall += reofferMs
			port.offer(ctx, row)
		} else if failure := port.finish(); failure != nil {
			t.Fatal(failure)
		}
	}
	if !slices.Equal(offers, []string{"nothing_due", "nothing_due", "uncertain", "delivered"}) {
		t.Fatalf("offers: %v", offers)
	}
	body, failure := client.listDecisions(ctx, "24h")
	if failure != nil {
		t.Fatal(failure)
	}
	var doc struct{ Decisions []decisionRow }
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	rows := doc.Decisions
	if len(rows) != 3 || rows[0].HeldCount != 1 || *rows[0].Outcome != "nothing_due" || rows[1].HeldCount != 23 || rows[1].Reason != "stale_idle_claim" || *rows[1].Outcome != "uncertain" || rows[2].HeldCount != 22 || *rows[2].Outcome != "delivered" || rows[2].Reason != "" {
		t.Fatalf("decision history: %s", body)
	}
}

func TestDigestNothingDueWithEligibleItemsReportsFailureWithoutReplaying(t *testing.T) {
	const id = "10000000-0000-4000-8000-000000000001"
	at := tickMoment{wall: 60000}
	flushes := 0
	client := coreClient{program: "/fake-core", run: func(spec invoke.Request, _ func() bool) (*invoke.Output, *invoke.Error) {
		var req struct{ Operation string }
		if err := json.Unmarshal(spec.Input, &req); err != nil {
			t.Fatal(err)
		}
		switch req.Operation {
		case "digest.checklist.flush":
			flushes++
			return &invoke.Output{Stdout: []byte(`{"identityId":"` + id + `","state":"nothing_due"}`)}, nil
		case "digest.stats.show":
			return &invoke.Output{Stdout: []byte(`{"stats":[{"identityId":"` + id + `","heldCount":23,"dueCount":22}]}`)}, nil
		default:
			t.Fatalf("unexpected %s", req.Operation)
			return nil, nil
		}
	}}
	port := tickObserver{core: client, clock: minuteClock{now: func() tickMoment { return at }}, minute: newTickMinute(at, 120000), failed: map[string]bool{}}
	row := tickObservation{id: id, heldCount: 23, oldestHeldAt: new(uint64(0)), mode: receivingMode{kind: "batch", intervalMs: 60000}}
	port.flush(t.Context(), row, "flush_count", false)
	port.flush(t.Context(), row, "flush_count", false)
	if !port.failed[id] || flushes != 1 || port.finish() == nil {
		t.Fatal("contradictory empty result was silent or retried")
	}
}

func TestDigestAutoCapMarksDueBeforeFlushAndNeverRetriesUncertain(t *testing.T) {
	const id = "10000000-0000-4000-8000-000000000001"
	at := tickMoment{wall: 60_000}
	calls := []string{}
	client := coreClient{program: "/fake-core", run: func(spec invoke.Request, _ func() bool) (*invoke.Output, *invoke.Error) {
		var request struct {
			Operation string `json:"operation"`
			Input     struct {
				ID   string `json:"identityId"`
				Busy bool   `json:"whenBusy"`
			} `json:"input"`
		}
		if err := json.Unmarshal(spec.Input, &request); err != nil || request.Input.ID != id {
			t.Fatalf("invalid Core request %s: %v", spec.Input, err)
		}
		calls = append(calls, request.Operation)
		switch request.Operation {
		case "digest.checklist.dueNow":
			return &invoke.Output{Stdout: []byte(`{"version":1}`)}, nil
		case "digest.checklist.flush":
			if !request.Input.Busy {
				t.Fatal("the exact auto cap did not permit the Core busy route")
			}
			return &invoke.Output{Stdout: []byte(`{"identityId":"` + id + `","state":"uncertain"}`)}, nil
		default:
			t.Fatalf("unexpected operation %q", request.Operation)
			return nil, nil
		}
	}}
	port := tickObserver{core: client, clock: minuteClock{now: func() tickMoment { return at }},
		minute: newTickMinute(at, 120_000), failed: map[string]bool{}, offers: map[string]offeredBacklog{}}
	oldest := at.wall
	row := tickObservation{id: id, mode: receivingMode{kind: "auto"},
		heldCount: 3, oldestHeldAt: &oldest, autoMaxCount: 3, autoMaxWaitMs: 90_000}
	port.offer(t.Context(), row)
	at.elapsed += reofferMs
	at.wall += reofferMs
	row.heldCount++
	port.offer(t.Context(), row)
	if !slices.Equal(calls, []string{"digest.checklist.dueNow", "digest.checklist.flush"}) || !port.failed[id] {
		t.Fatalf("offers = %v, refused = %t", calls, port.failed[id])
	}
	failure := port.finish()
	if failure == nil || failure.Code != "DIGEST_TICK_PARTIAL" {
		t.Fatalf("uncertain delivery was hidden: %+v", failure)
	}
}

func TestDecisionAfterTurnEndDelivery(t *testing.T) {
	const id = "10000000-0000-4000-8000-000000000001"
	ctx := t.Context()
	h, err := digesthistory.Open(ctx, t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if err := h.Baseline(ctx, id, 60000, 0, 0); err != nil {
		t.Fatal(err)
	}
	row := tickObservation{id: id, heldCount: 2, oldestHeldAt: new(uint64(59000)), mode: receivingMode{kind: "batch", intervalMs: 60000}}
	fail := func(ms uint64) {
		p := tickObserver{history: h, decided: map[string]decisionKey{}, clock: minuteClock{now: func() tickMoment { return tickMoment{wall: ms} }}}
		p.record(ctx, row, "interval_deadline", "not_idle")
		if len(p.errors) > 0 {
			t.Fatal(p.errors)
		}
	}
	fail(120000)
	fail(121000)
	event := digesthistory.Settlement{
		ChecklistID: "20000000-0000-4000-8000-000000000001", SettlementSequence: 1,
		ClaimedAtMs: 125000, SettledAtMs: new(uint64(126000)), Outcome: "delivered",
		Opportunity: new("turn_boundary"), SealedCount: new(uint64(1)), RetainedCount: 1,
		MembershipComplete: true, Items: []digesthistory.SettlementInput{{Sequence: 1, CreatedAtMs: 60000}},
	}
	if err := h.Record(ctx, id, event, 126000); err != nil {
		t.Fatal(err)
	}
	last, err := h.LastDelivery(ctx, id)
	if err != nil || last == nil || last.SettledAtMs != 126000 {
		t.Fatalf("turn end: %+v %v", last, err)
	}
	cutoffs := map[string]*uint64{id: &last.SettledAtMs}
	if got, err := h.DeliveryFailures(ctx, cutoffs); err != nil || got[id] != nil {
		t.Fatalf("failure survived delivery: %+v %v", got, err)
	}
	fail(180000)
	if got, err := h.DeliveryFailures(ctx, cutoffs); err != nil || got[id] == nil || got[id].SinceMs != 180000 {
		t.Fatalf("new failure: %+v %v", got, err)
	}
	rows, err := h.Decisions(ctx, 0, 180000)
	if err != nil || len(rows) != 2 || rows[0].AtMs != 120000 || rows[1].AtMs != 180000 {
		t.Fatalf("want failures at 120000 and 180000 around turn-end delivery, got %+v, %v", rows, err)
	}
}
