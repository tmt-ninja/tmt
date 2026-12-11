package digesthistory

import (
	"encoding/json"
	"errors"
	"testing"
)

func closedUsageFixture(t *testing.T, through, unit uint64, gap bool) []byte {
	t.Helper()
	from := through - min(through, lookback)
	buckets := make([]any, 0, (through-from)/usageStep)
	for at := from; at < through; at += usageStep {
		complete := !gap || at != 120_000
		covered := uint64(usageStep)
		if !complete {
			covered = 0
		}
		buckets = append(buckets, map[string]any{
			"fromMs": at, "toMs": at + usageStep, "inputTokens": unit, "coveredMs": covered,
			"complete": complete, "gap": !complete, "discontinuous": false,
		})
	}
	doc := map[string]any{
		"asOfMs": through + 100, "throughMs": through, "resolutionMs": usageStep,
		"retainedFromMs": through - min(through, 7_200_000),
		"identities": []any{map[string]any{
			"id": testMember, "found": true, "reporting": true,
			"latest": map[string]any{"consumption": map[string]any{"modelId": "gpt-5", "observedAtMs": through}},
			"windows": []any{map[string]any{
				"windowMs": lookback, "fromMs": from, "toMs": through, "bucketMs": usageStep, "buckets": buckets,
			}},
		}},
	}
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestUsageCaptureKeepsMissingMinutesAndReplacesOverlap(t *testing.T) {
	ctx := t.Context()
	store, err := Open(ctx, t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Baseline(ctx, testMember, 60_000, 0, 0); err != nil {
		t.Fatal(err)
	}
	partial := closedUsageFixture(t, 605_000, 2, true)
	if err := store.CaptureUsage(ctx, testMember, partial); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM usage_minutes").Scan(&count); err != nil || count != 9 {
		t.Fatalf("included a partial edge or dropped a complete minute: %d, %v", count, err)
	}
	read := func(start uint64) *uint64 {
		t.Helper()
		var input *uint64
		if err := store.db.QueryRowContext(ctx, "SELECT input_tokens FROM usage_minutes WHERE minute=?", start).Scan(&input); err != nil {
			t.Fatal(err)
		}
		return input
	}
	if got := read(60_000); got == nil || *got != 24 {
		t.Fatalf("completely covered minute = %v", got)
	}
	if got := read(120_000); got != nil {
		t.Fatalf("coverage gap was counted as %d", *got)
	}
	complete := closedUsageFixture(t, 605_000, 3, false)
	if err := store.CaptureUsage(ctx, testMember, complete); err != nil {
		t.Fatal(err)
	}
	for _, minute := range []uint64{60_000, 120_000} {
		if got := read(minute); got == nil || *got != 36 {
			t.Fatalf("minute %d was not replaced: %v", minute, got)
		}
	}
	if err := store.CaptureUsage(ctx, testMember, closedUsageFixture(t, 600_000, 4, false)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("backward watermark returned %v", err)
	}
	if got := read(60_000); got == nil || *got != 36 {
		t.Fatalf("backward page changed the stored minute: %v", got)
	}
}
