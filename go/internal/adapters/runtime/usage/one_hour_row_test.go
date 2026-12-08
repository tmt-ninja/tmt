package usage

import "testing"

// Native stores a model's usage row as a compact tuple of five members and
// adds a sixth, the one-hour cache write count, when it is not zero
// (tmt-adapters runtime/consumption.rs State::document :323-343; State::read
// :296-305 accepts five or six). The object form names it cacheWrite1hTokens
// (consumption/attribution.rs ModelUsage :8-20). A state native wrote for a
// Claude session with one-hour cache writes must read.
func TestCounterModelsReadNativeOneHourRow(t *testing.T) {
	for _, row := range []struct{ name, raw string }{
		{"five members", `[["claude-opus-5",10,1,0,5]]`},
		{"six members", `[["claude-opus-5",10,1,0,5,3]]`},
		{"object with the one-hour count", `[{"modelId":"claude-opus-5","inputTokens":10,"outputTokens":1,` +
			`"cachedInputTokens":0,"cacheWriteTokens":5,"cacheWrite1hTokens":3}]`},
	} {
		rows, ok := ReadCounterModels([]byte(row.raw))
		if !ok || len(rows) != 1 || rows[0].ModelID != "claude-opus-5" || rows[0].InputTokens != 10 {
			t.Errorf("%s: %s -> ok=%t rows=%+v", row.name, row.raw, ok, rows)
		}
	}
}
