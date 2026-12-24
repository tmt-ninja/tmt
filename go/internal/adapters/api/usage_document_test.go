package api

import (
	"encoding/json/v2"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// The history document's keys keep native's order. An optional field that is
// unset leaves no key, and an unset time is null.
func TestConsumptionDocumentKeepsItsBytes(t *testing.T) {
	number := func(n uint64) *uint64 { return &n }
	cause, tier := core.ConsumptionNoBinding, "priority"
	tokens := core.UsageTokens{InputTokens: 7, OutputTokens: 2, CachedInputTokens: 3}
	page := core.ConsumptionHistoryPage{AsOfMs: 9, ThroughMs: 8, RetainedFromMs: 1, ResolutionMs: 5, Identities: []core.ConsumptionIdentity{
		{ID: "gone"},
		{ID: "quiet", Found: true, Retired: true, Cause: &cause, Windows: []core.ConsumptionWindow{
			{WindowMs: 5, FromMs: 3, ToMs: 8, BucketMs: 5, Buckets: []core.ConsumptionBucket{{FromMs: 3, ToMs: 8, Gap: true}}}}},
		{ID: "busy", Found: true, Reporting: true, Cause: &cause, AvailableFromMs: number(2), LastSampleAtMs: number(4), Windows: []core.ConsumptionWindow{
			{WindowMs: 5, FromMs: 3, ToMs: 8, BucketMs: 5, ResolutionMs: number(5), RetainedFromMs: number(1), Buckets: []core.ConsumptionBucket{{
				FromMs: 3, ToMs: 8, CoveredMs: 5, UsageTokens: tokens, Complete: true, CacheWriteTokens: number(0),
				ByModel: []core.UsageModel{{ModelID: "m", UsageTokens: tokens}}, ByDriver: []core.UsageDriver{}, ServiceTier: &tier}}}}},
	}}
	got, err := json.Marshal(consumptionDocument(page), json.Deterministic(true))
	want := `{"asOfMs":9,"throughMs":8,"retainedFromMs":1,"resolutionMs":5,"identities":[{"id":"gone","found":false},` +
		`{"id":"quiet","found":true,"reporting":false,"availableFromMs":null,"lastSampleAtMs":null,"latest":null,"windows":[` +
		`{"windowMs":5,"fromMs":3,"toMs":8,"bucketMs":5,"buckets":[{"fromMs":3,"toMs":8,"inputTokens":0,"outputTokens":0,"cachedInputTokens":0,"coveredMs":0,"complete":false,"gap":true,"discontinuous":false}]}],` +
		`"cause":"no_binding","retired":true},` +
		`{"id":"busy","found":true,"reporting":true,"availableFromMs":2,"lastSampleAtMs":4,"latest":null,"windows":[` +
		`{"windowMs":5,"fromMs":3,"toMs":8,"bucketMs":5,"buckets":[{"fromMs":3,"toMs":8,"inputTokens":7,"outputTokens":2,"cachedInputTokens":3,"coveredMs":5,"complete":true,"gap":false,"discontinuous":false,` +
		`"cacheWriteTokens":0,"byModel":[{"modelId":"m","inputTokens":7,"outputTokens":2,"cachedInputTokens":3}],"byDriver":[],"serviceTier":"priority"}],` +
		`"resolutionMs":5,"availableFromMs":null,"retainedFromMs":1}]}]}`
	if err != nil || string(got) != want {
		t.Fatalf("%v\n got %s\nwant %s", err, got, want)
	}
}
