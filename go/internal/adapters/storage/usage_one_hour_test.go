package storage

import (
	jsonv1 "encoding/json"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func oneHourRow(model string, input uint64, write *uint64, long core.OneHourTokens) core.UsageModel {
	return core.UsageModel{ModelID: model, UsageTokens: core.UsageTokens{InputTokens: input, OutputTokens: 1},
		CacheWriteTokens: write, CacheWrite1hTokens: long}
}

func count(n uint64) *uint64 { return &n }

// The resume document's consumption holds native's compact model rows with
// five or six members (runtime/consumption.rs State::read :296-305).
func TestResumeConsumptionReadsNativeOneHourRow(t *testing.T) {
	const head = `{"epoch":"11111111-1111-4111-8111-111111111111","sequence":2,"observedAtMs":5,` +
		`"inputTokens":10,"outputTokens":1,"cachedInputTokens":0,"complete":true,"gap":false,"deltaByModel":`
	reading, ok := resumeConsumptionReading(jsontext.Value(head + `[["model-a",10,1,0,5,3]]}`))
	if !ok || len(reading.DeltaByModel) != 1 || reading.DeltaByModel[0].CacheWrite1hTokens != 3 {
		t.Fatalf("six members = %+v, %t", reading.DeltaByModel, ok)
	}
	reading, ok = resumeConsumptionReading(jsontext.Value(head + `[["model-a",10,1,0,5]]}`))
	if !ok || len(reading.DeltaByModel) != 1 || reading.DeltaByModel[0].CacheWrite1hTokens != 0 {
		t.Fatalf("five members = %+v, %t", reading.DeltaByModel, ok)
	}
	if _, ok := resumeConsumptionReading(jsontext.Value(head + `[["model-a",10,1,0,5,3,0]]}`)); ok {
		t.Fatal("seven members read")
	}
}

// Native ModelUsage::valid long_writes_fit (consumption/attribution.rs:40-46).
func TestUsageModelsRequireOneHourWritesInsideKnownWrites(t *testing.T) {
	total := core.UsageTokens{InputTokens: 10, OutputTokens: 1}
	for name, test := range map[string]struct {
		row  core.UsageModel
		want bool
	}{
		"inside the writes":    {oneHourRow("a", 10, count(5), 3), true},
		"all of the writes":    {oneHourRow("a", 10, count(5), 5), true},
		"more than the writes": {oneHourRow("a", 10, count(5), 6), false},
		"of an unknown write":  {oneHourRow("a", 10, nil, 1), false},
		"none, writes unknown": {oneHourRow("a", 10, nil, 0), true},
	} {
		if got := validUsageModels([]core.UsageModel{test.row}, total); got != test.want {
			t.Errorf("%s: valid = %t, want %t", name, got, test.want)
		}
	}
}

// Native ModelUsage::merge (:47-63).
func TestMergeUsageModelsAddsOneHourWrites(t *testing.T) {
	rows := mergeUsageModels([]core.UsageModel{oneHourRow("a", 10, count(5), 3)}, []core.UsageModel{oneHourRow("a", 10, count(4), 2)})
	if len(rows) != 1 || rows[0].CacheWriteTokens == nil || *rows[0].CacheWriteTokens != 9 || rows[0].CacheWrite1hTokens != 5 {
		t.Fatalf("known writes = %+v, want 9 with 5 for one hour", rows)
	}
	rows = mergeUsageModels(rows, []core.UsageModel{oneHourRow("a", 10, nil, 0)})
	if len(rows) != 1 || rows[0].CacheWriteTokens != nil || rows[0].CacheWrite1hTokens != 0 {
		t.Fatalf("after an unknown write count = %+v, want neither", rows)
	}
}

// Native wake_turns.rs subtract (:199-221): the one-hour part comes out the
// same way and stays inside the known writes, else it is zero.
func TestSubtractWakeModelsTakesOutOneHourWrites(t *testing.T) {
	for name, test := range map[string]struct {
		now, start core.UsageModel
		write      *uint64
		long       uint64
	}{
		"both known":                 {oneHourRow("a", 30, count(20), 9), oneHourRow("a", 10, count(5), 4), count(15), 5},
		"start had more for an hour": {oneHourRow("a", 30, count(20), 3), oneHourRow("a", 10, count(5), 4), count(15), 0},
		"start's writes unknown":     {oneHourRow("a", 30, count(20), 9), oneHourRow("a", 10, nil, 0), nil, 0},
		"more than what is left":     {oneHourRow("a", 30, count(20), 19), oneHourRow("a", 10, count(18), 1), count(2), 0},
	} {
		rows := subtractWakeModels([]core.UsageModel{test.now}, []core.UsageModel{test.start})
		if len(rows) != 1 || (rows[0].CacheWriteTokens == nil) != (test.write == nil) ||
			test.write != nil && *rows[0].CacheWriteTokens != *test.write || uint64(rows[0].CacheWrite1hTokens) != test.long {
			t.Errorf("%s: rows = %+v, want writes %v with %d for one hour", name, rows, test.write, test.long)
		}
	}
}

// Native ModelUsage.cache_write_1h_tokens is a u64 with a serde default
// (consumption/attribution.rs:6-19): it may be omitted, zero or positive in
// a stored named row, and an explicit null is no row. Go-1's read.
func TestStoredNamedModelRowRefusesANullOneHourCount(t *testing.T) {
	const row = `{"modelId":"model-a","inputTokens":10,"outputTokens":1,"cachedInputTokens":0,"cacheWriteTokens":5`
	for name, test := range map[string]struct {
		tail string
		ok   bool
		long uint64
	}{
		"omitted":  {`}`, true, 0},
		"zero":     {`,"cacheWrite1hTokens":0}`, true, 0},
		"positive": {`,"cacheWrite1hTokens":3}`, true, 3},
		"null":     {`,"cacheWrite1hTokens":null}`, false, 0},
	} {
		// A bucket's details, the latest reading and a baseline go through
		// decodeUsageJSON.
		var details usageDetails
		err := decodeUsageJSON([]byte(`{"byModel":[`+row+test.tail+`]}`), &details)
		if (err == nil) != test.ok || test.ok && uint64(details.ByModel[0].CacheWrite1hTokens) != test.long {
			t.Errorf("%s in bucket details: %+v, %v", name, details.ByModel, err)
		}
		// The resume document's consumption with named rows.
		const head = `{"epoch":"11111111-1111-4111-8111-111111111111","sequence":2,"observedAtMs":5,` +
			`"inputTokens":10,"outputTokens":1,"cachedInputTokens":0,"complete":true,"gap":false,"deltaByModel":[`
		reading, ok := resumeConsumptionReading(jsontext.Value(head + row + test.tail + `]}`))
		if ok != test.ok || ok && uint64(reading.DeltaByModel[0].CacheWrite1hTokens) != test.long {
			t.Errorf("%s in the resume document: %+v, %t", name, reading.DeltaByModel, ok)
		}
	}
}

// Zero is never written out (native skip_serializing_if is_zero,
// consumption/attribution.rs:17-18), by the store's own writer and by
// encoding/json alike; a count is written after cacheWriteTokens.
func TestModelRowWritesTheOneHourCountOnlyWhenNotZero(t *testing.T) {
	for long, want := range map[core.OneHourTokens]string{
		0: `{"modelId":"a","inputTokens":10,"outputTokens":1,"cachedInputTokens":0,"cacheWriteTokens":5}`,
		3: `{"modelId":"a","inputTokens":10,"outputTokens":1,"cachedInputTokens":0,"cacheWriteTokens":5,"cacheWrite1hTokens":3}`,
	} {
		row := oneHourRow("a", 10, count(5), long)
		stored, err := json.Marshal(row)
		if err != nil || string(stored) != want {
			t.Errorf("the store writes %s (%v), want %s", stored, err, want)
		}
		printed, err := jsonv1.Marshal(row)
		if err != nil || string(printed) != want {
			t.Errorf("encoding/json writes %s (%v), want %s", printed, err, want)
		}
	}
}
