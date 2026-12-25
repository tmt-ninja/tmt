package api

import (
	"encoding/json/jsontext"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// Native api/timeline.rs::ordered_pages_require_canonical_cursor_and_bounded_limit.
func TestOpsResponseTimelineRequiresCanonicalEntryCursor(t *testing.T) {
	const base = `{"identityId":"01234567-89ab-4def-8123-456789abcdef"`
	for _, test := range []struct {
		input  string
		limit  uint64
		before *uint64
	}{
		{"", 50, nil},
		{`,"limit":1,"before":"ce_1"`, 1, new(uint64(1))},
		{`,"limit":50,"before":"ce_9007199254740991"`, 50, new(uint64(core.MaxJSSafeInteger))},
	} {
		query, ok := decodeOpsResponseTimeline(jsontext.Value(base+test.input+"}"), 100)
		if !ok || query.Limit != test.limit || query.NowMs != 100 ||
			(query.BeforeSequence == nil) != (test.before == nil) ||
			query.BeforeSequence != nil && *query.BeforeSequence != *test.before {
			t.Fatalf("timeline %q = %+v, %t", test.input, query, ok)
		}
	}
	for input, want := range map[string]bool{"": false, `,"includeWaiting":false`: false, `,"includeWaiting":true`: true} {
		if query, ok := decodeOpsResponseTimeline(jsontext.Value(base+input+"}"), 100); !ok || query.IncludeWaiting != want {
			t.Fatalf("timeline %q = %+v, %t", input, query, ok)
		}
	}
	for _, input := range []string{
		`,"limit":0`, `,"limit":51`, `,"limit":null`, `,"before":null`, `,"before":1`,
		`,"before":"ce_01"`, `,"before":"ce_0"`, `,"before":"ce_9007199254740992"`,
		`,"before":"rsp_1"`, `,"after":"ce_1"`, `,"includeWaiting":null`, `,"includeWaiting":1`,
	} {
		if _, ok := decodeOpsResponseTimeline(jsontext.Value(base+input+"}"), 100); ok {
			t.Errorf("accepted timeline input %q", input)
		}
	}
}
