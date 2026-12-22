package pricing

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestBuiltInPricesUseTheCanonicalAsset(t *testing.T) {
	source, err := os.ReadFile("../../../../../extensions/tmt-digest/pricing/pricing-v2.json")
	if err != nil || !bytes.Equal(source, embedded) {
		t.Fatalf("built-in pricing file differs from canonical bytes: %v", err)
	}
	if BuiltIn() == nil {
		t.Fatal("built-in price table is invalid")
	}
}

func TestListPricesDistinguishRetainedCacheWritesAndUnpricedTokens(t *testing.T) {
	writes := uint64(100_000)
	quote, reason := BuiltIn().Quote("claude-opus-5-5", 7, Tokens{Input: 1_000_000, Write: &writes, Write1h: 80_000})
	if reason != "" || quote.USDMicros != 4_340_000 || quote.LowerBound {
		t.Fatalf("hour write was not charged separately: %+v, %q", quote, reason)
	}
	quote, reason = BuiltIn().Quote("claude-opus-5-5", 7, Tokens{Input: 1_000})
	if reason != "" || !quote.LowerBound || quote.USDMicros != 4_000 {
		t.Fatalf("missing write tokens were not marked a floor: %+v, %q", quote, reason)
	}
	quote, reason = BuiltIn().Quote(unbilledModel, 7, Tokens{Input: 1_000})
	if reason != "" || quote.LowerBound || quote.USDMicros != 0 {
		t.Fatalf("unbilled model: %+v, %q", quote, reason)
	}
	if _, reason := BuiltIn().Quote("unknown", 7, Tokens{}); reason != NoPrice {
		t.Fatalf("unknown zero-token model returned %q", reason)
	}
}

func TestListPricesCoverCurrentAstraAndNeonModels(t *testing.T) {
	writes := uint64(0)
	tokens := Tokens{Input: 2_000_000, Cached: 1_000_000, Write: &writes, Output: 1_000_000}
	for model, want := range map[string]uint64{
		"gpt-6.3-astra": 48_400_000, "gemini-4-neon": 18_150_000, "gemini-4-neon-low": 18_150_000,
		"gemini-4-neon-medium": 18_150_000, "gemini-4-neon-high": 18_150_000,
	} {
		if quote, reason := BuiltIn().Quote(model, 7, tokens); reason != "" || quote.USDMicros != want || quote.LowerBound {
			t.Errorf("%s: got %+v, %q, want %d", model, quote, reason, want)
		}
	}
	if _, reason := BuiltIn().Quote("gpt-6.4-astra", 7, tokens); reason != NoPrice {
		t.Errorf("an unlisted version borrowed a price: %q", reason)
	}
}

func TestQuoteWithExplanationUsesMatchedEffectiveRowAndCategories(t *testing.T) {
	writes := uint64(0)
	tokens := Tokens{Input: 1_000_000, Cached: 0, Write: &writes, Output: 1_000_000}
	before := uint64(time.Date(2026, 11, 30, 23, 59, 59, 0, time.UTC).UnixMilli())
	on := uint64(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).UnixMilli())

	qBefore, expBefore, rBefore := BuiltIn().QuoteWithExplanation("gemini-4-argon", before, tokens)
	if rBefore != "" || qBefore.USDMicros != 12_000_000 || qBefore.EffectiveFrom != nil {
		t.Fatalf("before effectiveFrom quote = %+v, %q", qBefore, rBefore)
	}
	if expBefore.PricingVersion != BuiltIn().version || expBefore.Model == nil || *expBefore.Model != "gemini-4-argon" ||
		expBefore.EffectiveFrom != nil || expBefore.Source == nil || *expBefore.Source != "https://ai.google.dev/gemini-api/docs/pricing" ||
		expBefore.AsOf == nil || *expBefore.AsOf != "2026-11-27" || expBefore.Reason != nil {
		t.Fatalf("before effectiveFrom explanation = %+v", expBefore)
	}
	// Quote JSON shape must remain unchanged.
	rawQuote, err := json.Marshal(qBefore)
	if err != nil {
		t.Fatal(err)
	}
	var quoteKeys map[string]any
	if err := json.Unmarshal(rawQuote, &quoteKeys); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"source", "asOf", "reason", "priceExplanation"} {
		if _, present := quoteKeys[forbidden]; present {
			t.Fatalf("Quote JSON unexpectedly contains %q: %s", forbidden, rawQuote)
		}
	}

	qOn, expOn, rOn := BuiltIn().QuoteWithExplanation("gemini-4-argon", on, tokens)
	if rOn != "" || qOn.USDMicros != 24_000_000 || qOn.EffectiveFrom == nil || *qOn.EffectiveFrom != "2026-12-01" {
		t.Fatalf("on effectiveFrom quote = %+v, %q", qOn, rOn)
	}
	if expOn.PricingVersion != BuiltIn().version || expOn.Model == nil || *expOn.Model != "gemini-4-argon" ||
		expOn.EffectiveFrom == nil || *expOn.EffectiveFrom != "2026-12-01" ||
		expOn.Source == nil || *expOn.Source != "https://ai.google.dev/gemini-api/docs/pricing" ||
		expOn.AsOf == nil || *expOn.AsOf != "2026-11-27" || expOn.Reason != nil {
		t.Fatalf("on effectiveFrom explanation = %+v", expOn)
	}

	// Unknown model stays no_price with no row fields.
	qUnknown, expUnknown, rUnknown := BuiltIn().QuoteWithExplanation("gpt-6.4-astra", on, tokens)
	if rUnknown != NoPrice || qUnknown.USDMicros != 0 || expUnknown.PricingVersion != BuiltIn().version ||
		expUnknown.Model != nil || expUnknown.EffectiveFrom != nil || expUnknown.Source != nil || expUnknown.AsOf != nil ||
		expUnknown.Reason == nil || *expUnknown.Reason != string(NoPrice) {
		t.Fatalf("unknown model = %+v, %+v, %q", qUnknown, expUnknown, rUnknown)
	}

	// Unbilled model reports its synthetic zero-rate row.
	_, expFree, rFree := BuiltIn().QuoteWithExplanation(unbilledModel, on, Tokens{Input: 1_000})
	if rFree != "" || expFree.Model == nil || *expFree.Model != unbilledModel ||
		expFree.Source == nil || *expFree.Source != unbilledSource ||
		expFree.AsOf == nil || *expFree.AsOf != BuiltIn().version || expFree.Reason != nil {
		t.Fatalf("unbilled model explanation = %+v, %q", expFree, rFree)
	}

	// Custom table: dated-only model before start stays no_price; missing output rate reports class_price_missing.
	custom := Parse([]byte(`{
		"schema": "tmt-digest-pricing-v2",
		"version": "2026-12-18",
		"basis": "standard-list",
		"models": [
			{
				"modelId": "dated-only",
				"effectiveFrom": "2026-12-01",
				"usdMicrosPerMillion": {"input": 1000000, "cachedInput": 100000, "cacheWrite": 1000000, "output": 2000000},
				"source": "https://example.com/dated",
				"asOf": "2026-12-18"
			},
			{
				"modelId": "partial-model",
				"effectiveFrom": null,
				"usdMicrosPerMillion": {"input": 1000000, "cachedInput": 100000, "cacheWrite": 1000000, "output": null},
				"source": "https://example.com/partial",
				"asOf": "2026-12-18"
			}
		]
	}`))
	if custom == nil {
		t.Fatal("failed to parse custom pricing table")
	}
	_, expDated, rDated := custom.QuoteWithExplanation("dated-only", before, tokens)
	if rDated != NoPrice || expDated.Model != nil || expDated.Reason == nil || *expDated.Reason != string(NoPrice) {
		t.Fatalf("dated-only before effectiveFrom = %+v, %q", expDated, rDated)
	}
	_, expPartial, rPartial := custom.QuoteWithExplanation("partial-model", on, tokens)
	if rPartial != ClassPriceMissing || expPartial.PricingVersion != "2026-12-18" ||
		expPartial.Model == nil || *expPartial.Model != "partial-model" ||
		expPartial.Source == nil || *expPartial.Source != "https://example.com/partial" ||
		expPartial.AsOf == nil || *expPartial.AsOf != "2026-12-18" ||
		expPartial.Reason == nil || *expPartial.Reason != string(ClassPriceMissing) {
		t.Fatalf("partial-model explanation = %+v, %q", expPartial, rPartial)
	}
}
