package usage

import (
	"encoding/json"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// Native stores a model's usage row as a compact tuple of five members and
// adds a sixth, the one-hour cache write count, when it is not zero
// (tmt-adapters runtime/consumption.rs State::document :323-343; State::read
// :296-305 accepts five or six). The object form names it cacheWrite1hTokens
// (consumption/attribution.rs ModelUsage :8-20). A state native wrote for a
// Claude session with one-hour cache writes must read.
func TestCounterModelsReadNativeOneHourRow(t *testing.T) {
	for _, row := range []struct {
		name, raw string
		long      uint64
	}{
		{"five members", `[["claude-opus-5",10,1,0,5]]`, 0},
		{"six members", `[["claude-opus-5",10,1,0,5,3]]`, 3},
		{"object with the one-hour count", `[{"modelId":"claude-opus-5","inputTokens":10,"outputTokens":1,` +
			`"cachedInputTokens":0,"cacheWriteTokens":5,"cacheWrite1hTokens":3}]`, 3},
	} {
		rows, ok := ReadCounterModels([]byte(row.raw))
		if !ok || len(rows) != 1 || rows[0].ModelID != "claude-opus-5" || rows[0].InputTokens != 10 ||
			uint64(rows[0].CacheWrite1hTokens) != row.long {
			t.Errorf("%s: %s -> ok=%t rows=%+v, want the one-hour count %d", row.name, row.raw, ok, rows, row.long)
		}
	}
	// Native ModelUsage::valid long_writes_fit (attribution.rs:40-46): the
	// one-hour part is zero or within a known write count. Seven members is
	// no row (State::read :299).
	for name, raw := range map[string]string{
		"more one-hour writes than writes":          `[["claude-opus-5",10,1,0,5,6]]`,
		"one-hour writes of an unknown write count": `[["claude-opus-5",10,1,0,null,1]]`,
		"seven members": `[["claude-opus-5",10,1,0,5,3,0]]`,
		"object with more than its writes": `[{"modelId":"claude-opus-5","inputTokens":10,"outputTokens":1,` +
			`"cachedInputTokens":0,"cacheWriteTokens":5,"cacheWrite1hTokens":6}]`,
		// Native's serde default covers an omitted member only: null is no u64.
		"object with a null one-hour count": `[{"modelId":"claude-opus-5","inputTokens":10,"outputTokens":1,` +
			`"cachedInputTokens":0,"cacheWriteTokens":5,"cacheWrite1hTokens":null}]`,
	} {
		if rows, ok := ReadCounterModels([]byte(raw)); ok {
			t.Errorf("%s: %s read as %+v", name, raw, rows)
		}
	}
}

// Native State::document (:323-343) writes the sixth member only when it is
// not zero.
func TestCounterModelTuplesWriteTheOneHourCountOnlyWhenNotZero(t *testing.T) {
	five := uint64(5)
	data, err := json.Marshal(CounterModelTuples([]core.UsageModel{
		{ModelID: "a", UsageTokens: core.UsageTokens{InputTokens: 10, OutputTokens: 1}, CacheWriteTokens: &five, CacheWrite1hTokens: 3},
		{ModelID: "b", UsageTokens: core.UsageTokens{InputTokens: 10, OutputTokens: 1}, CacheWriteTokens: &five},
		{ModelID: "c", UsageTokens: core.UsageTokens{InputTokens: 10, OutputTokens: 1}},
	}))
	const want = `[["a",10,1,0,5,3],["b",10,1,0,5],["c",10,1,0,null]]`
	if err != nil || string(data) != want {
		t.Fatalf("tuples = %s (%v), want %s", data, err, want)
	}
}

// Native ModelUsage::merge (attribution.rs:47-63) through attribution::add:
// the one-hour parts add up with the writes, and an unknown write count
// leaves nothing for them to be part of.
func TestGroupMessageMergesOneHourWrites(t *testing.T) {
	model := "a"
	write := func(n uint64) *uint64 { return &n }
	message := func(cache *uint64, long core.OneHourTokens) *Message {
		return &Message{Counts: core.UsageCounts{Input: 20, Output: 1}, CacheWrite: cache, CacheWrite1h: long, Model: &model}
	}
	rows := groupMessage([]core.UsageModel{}, message(write(10), 8))
	rows = groupMessage(rows, message(write(4), 0))
	if len(rows) != 1 || rows[0].CacheWriteTokens == nil || *rows[0].CacheWriteTokens != 14 || rows[0].CacheWrite1hTokens != 8 {
		t.Fatalf("known writes = %+v, want 14 writes with 8 for one hour", rows)
	}
	rows = groupMessage(rows, message(nil, 0))
	if len(rows) != 1 || rows[0].CacheWriteTokens != nil || rows[0].CacheWrite1hTokens != 0 {
		t.Fatalf("after an unknown write count = %+v, want no writes and no one-hour part", rows)
	}
}
