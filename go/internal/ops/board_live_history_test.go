package ops

import (
	"strconv"
	"testing"
	"time"
)

func TestActivityLiveHistory(t *testing.T) {
	const cut = 9_000_000
	ids := []string{"agent"}
	for i := range 16 {
		ids = append(ids, strconv.Itoa(i))
	}
	var buckets []any
	for i := range int(liveSlots) {
		start := uint64(cut-liveHourMS) + uint64(i)*rateSlotMS
		buckets = append(buckets, Obj("fromMs", Num(start), "toMs", Num(start+rateSlotMS), "coveredMs", Num(rateSlotMS), "complete", true, "gap", false, "discontinuous", false, "inputTokens", Num(1), "cachedInputTokens", Num(0), "outputTokens", Num(0)))
	}
	through := uint64(cut)
	pages := 0
	read := func(op string, q any, limit time.Duration) (any, *SquadError) {
		pages++
		batch, _ := Arr(Path(q, "identityIds"))
		slots, _ := U64(Path(q, "maxBuckets"))
		at, _ := U64(Path(q, "throughMs"))
		if op != "consumption.history" || len(batch) > 16 || limit <= 0 || limit > 4*time.Second || slots != 720 || at != cut {
			t.Fatal("wrong history request")
		}
		var rows []any
		for _, id := range batch {
			if id != "agent" {
				rows = append(rows, Obj("id", id, "found", false))
				continue
			}
			rows = append(rows, Obj("id", id, "found", true, "reporting", true, "availableFromMs", Num(cut-liveHourMS), "windows", []any{Obj("windowMs", Num(liveHourMS), "fromMs", Num(cut-liveHourMS), "toMs", Num(cut), "bucketMs", Num(rateSlotMS), "buckets", buckets)}))
		}
		return Obj("asOfMs", Num(cut+6000), "throughMs", Num(through), "retainedFromMs", Num(cut-7200000), "resolutionMs", Num(rateSlotMS), "identities", rows), nil
	}
	seeds, ok := readLiveHistory(ids, cut, read)
	if !ok || pages != 2 || len(seeds) != 1 || len(seeds["agent"].buckets) != 720 {
		t.Fatalf("seed admission %v pages %d", ok, pages)
	}
	r := newBoardRate(liveHourMS)
	r.seed(rateInput{resumes: map[string]any{"agent": nil}}, seeds, cut)
	for _, window := range []TokenWindow{60000, 300000, 600000, 1800000, 3600000} {
		got, ok := r.reading(cut-1, window)
		if !ok || got.tokens != uint64(window)/rateSlotMS {
			t.Fatalf("%d: %+v", window, got)
		}
	}
	through += rateSlotMS
	if _, ok := readLiveHistory(ids, cut, read); ok {
		t.Fatal("admitted a different cut")
	}
}

func TestActivityLiveHistoryRosterChange(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	home := a.view.home
	home.workspace.Preferences.LiveBoardOff = false
	home.live.input.resumes = map[string]any{"first": nil}
	a.sampleMeters(9000000)
	if _, ok := a.liveHistoryJob(); !ok {
		t.Fatal("missing initial read")
	}
	if _, ok := a.liveHistoryJob(); ok {
		t.Fatal("duplicate read")
	}
	home.live.input.resumes = map[string]any{"second": nil}
	a.sampleMeters(9005000)
	if a.history.meter.rate.members["first"] != nil || !a.history.due {
		t.Fatal("old member still visible or new read lost")
	}
}
