//go:build darwin || linux

package agy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

func TestAgyUsageExplicitModelOverridesHookFallback(t *testing.T) {
	const fields = `{"step_index":1,"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","input_tokens":8,"output_tokens":2`
	for _, tc := range []struct{ field, want string }{
		{"", "gemini-4-argon-high"},
		{`,"model":"gemini-3.8-flash"`, "gemini-3.8-flash"},
		{`,"model":"auto"`, ""},
		{`,"model":"Auto"`, ""},
		{`,"model":null`, ""},
		{`,"model":"invalid model"`, ""},
	} {
		message, ok := agyUsageMessage([]byte(fields+tc.field+"}"), "gemini-4-argon-high")
		if !ok || message == nil || message.Counts != (core.UsageCounts{Input: 8, Output: 2}) ||
			tc.want != "" && (message.Model == nil || *message.Model != tc.want) ||
			tc.want == "" && message.Model != nil {
			t.Fatalf("model %q: %+v", tc.field, message)
		}
	}
	message, ok := agyUsageMessage([]byte(fields+"}"), "")
	if !ok || message == nil || message.Model != nil {
		t.Fatalf("absent fallback: %+v", message)
	}
}

func TestAgyUsageBaselinesHistoryWithoutHookAttribution(t *testing.T) {
	root := t.TempDir()
	const locator = "history.jsonl"
	const response = `{"step_index":INDEX,"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","input_tokens":8,"output_tokens":2}`
	first := strings.Replace(response, "INDEX", "1", 1) + "\n"
	path := filepath.Join(root, locator)
	if err := os.WriteFile(path, []byte(first), 0600); err != nil {
		t.Fatal(err)
	}
	read := func(previous *core.UsageCounterState, at uint64) *core.UsageCounterState {
		t.Helper()
		source, err := usage.ReadScopedSource(t.Context(), root, locator)
		if err != nil || source == nil {
			t.Fatalf("read source: %v", err)
		}
		const observed = "gemini-4-argon"
		fallback := ""
		if previous != nil {
			fallback = observed
		}
		state := usage.Appended(t.Context(), source, previous, at, func(line []byte) (*usage.Message, bool) {
			return agyUsageMessage(line, fallback)
		}, false)
		if state == nil {
			t.Fatal("missing usage baseline")
		}
		adjustAgyReading(state, previous, observed)
		return state
	}
	baseline := read(nil, 1000)
	if baseline.Value.ModelID != nil || len(baseline.Value.DeltaByModel) != 0 || baseline.Value.InputTokens != 0 {
		t.Fatalf("historical attribution: %+v", baseline.Value)
	}
	nextRecord := strings.Replace(response, "INDEX", "2", 1) + "\n"
	if err := os.WriteFile(path, []byte(first+nextRecord), 0600); err != nil {
		t.Fatal(err)
	}
	next := read(baseline, 1001)
	if next.Value.UsageTokens != (core.UsageTokens{InputTokens: 8, OutputTokens: 2}) ||
		next.Value.ModelID == nil || *next.Value.ModelID != "gemini-4-argon" {
		t.Fatalf("appended attribution: %+v", next.Value)
	}
}

func TestAgyUsageNeedsExactOwnedStop(t *testing.T) {
	const stop = `{"type":"command","command":"'/private/example/tmt' __hook agy","timeout":3}`
	for _, tc := range []struct {
		record string
		owned  bool
	}{
		{`{"tmt":{"Stop":[` + stop + `]}}`, true},
		{`{"other":{"Stop":[` + stop + `]}}`, false},
		{`{"tmt":{"Stop":[` + stop + "," + stop + `]}}`, false},
		{`{"tmt":{"Stop":[` + strings.Replace(stop, `"timeout":3`, `"timeout":4`, 1) + `]}}`, false},
	} {
		if got := ownedAgyHookDocument([]byte(tc.record), "Stop"); got != tc.owned {
			t.Fatalf("owned Stop = %v, want %v for %s", got, tc.owned, tc.record)
		}
	}
}
