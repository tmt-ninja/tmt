package digesthistory

import (
	"encoding/json"
	"errors"
	"testing"
)

const (
	usageStep = 5_000
	lookback  = 600_000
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

func TestUsageCaptureKeepsOnlyTheWatermarkAndModel(t *testing.T) {
	ctx := t.Context()
	store, err := Open(ctx, t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Baseline(ctx, testMember, 60_000, 0, 0); err != nil {
		t.Fatal(err)
	}
	observed := func() (through uint64, model string) {
		t.Helper()
		if err := store.db.QueryRowContext(ctx, "SELECT through,model_id FROM usage_state WHERE id=?", testMember).Scan(&through, &model); err != nil {
			t.Fatal(err)
		}
		return through, model
	}
	if err := store.CaptureUsage(ctx, testMember, closedUsageFixture(t, 605_000, 2, false)); err != nil {
		t.Fatal(err)
	}
	if through, model := observed(); through != 605_000 || model != "gpt-5" {
		t.Fatalf("watermark = %d %q", through, model)
	}
	if err := store.CaptureUsage(ctx, testMember, closedUsageFixture(t, 600_000, 4, false)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("backward watermark returned %v", err)
	}
	if through, _ := observed(); through != 605_000 {
		t.Fatalf("backward page moved the watermark to %d", through)
	}
}
