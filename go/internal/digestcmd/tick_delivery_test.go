package digestcmd

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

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
