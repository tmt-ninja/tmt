package pricing

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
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

func TestQuoteReturnsMatchedRowAcrossEffectiveDates(t *testing.T) {
	before := uint64(time.Date(2026, 11, 30, 23, 59, 59, 0, time.UTC).UnixMilli())
	on := uint64(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).UnixMilli())
	writes := uint64(0)
	tokens := Tokens{Input: 1_000_000, Write: &writes, Output: 1_000_000}

	early, reason := BuiltIn().Quote("gemini-4-argon", before, tokens)
	if reason != "" || early.USDMicros != 12_000_000 || early.Row == nil {
		t.Fatalf("before effectiveFrom: quote=%+v reason=%q", early, reason)
	}
	if early.Row.Model != "gemini-4-argon" || early.Row.EffectiveFrom != nil ||
		early.Row.Source != "https://ai.google.dev/gemini-api/docs/pricing" || early.Row.AsOf != "2026-11-27" {
		t.Fatalf("before effectiveFrom row = %+v", early.Row)
	}

	later, reason := BuiltIn().Quote("gemini-4-argon", on, tokens)
	if reason != "" || later.USDMicros != 24_000_000 || later.Row == nil {
		t.Fatalf("on effectiveFrom: quote=%+v reason=%q", later, reason)
	}
	if later.Row.Model != "gemini-4-argon" || later.Row.EffectiveFrom == nil || *later.Row.EffectiveFrom != "2026-12-01" ||
		later.Row.Source != "https://ai.google.dev/gemini-api/docs/pricing" || later.Row.AsOf != "2026-11-27" {
		t.Fatalf("on effectiveFrom row = %+v", later.Row)
	}

	raw, err := json.Marshal(later)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"source"`) || strings.Contains(string(raw), `"asOf"`) || strings.Contains(string(raw), `"Row"`) {
		t.Fatalf("Quote JSON gained unexpected row fields: %s", raw)
	}

	unbilled, reason := BuiltIn().Quote(unbilledModel, on, tokens)
	if reason != "" || unbilled.USDMicros != 0 || unbilled.Row == nil ||
		unbilled.Row.Model != unbilledModel || unbilled.Row.Source != unbilledSource || unbilled.Row.AsOf != BuiltIn().Version() {
		t.Fatalf("unbilled quote = %+v, reason=%q", unbilled, reason)
	}

	missing, reason := BuiltIn().Quote("unknown-model", on, tokens)
	if reason != NoPrice || missing.Row != nil {
		t.Fatalf("unknown model: quote=%+v reason=%q", missing, reason)
	}

	partialTable := Parse([]byte(`{
		"schema": "tmt-digest-pricing-v2",
		"version": "2026-12-18",
		"basis": "standard-list",
		"models": [{
			"modelId": "partial-model",
			"effectiveFrom": null,
			"usdMicrosPerMillion": {"input": 1000000, "cachedInput": null, "cacheWrite": null, "output": null},
			"source": "https://example.com/pricing",
			"asOf": "2026-12-18"
		}]
	}`))
	if partialTable == nil {
		t.Fatal("failed to parse partial test table")
	}
	noClass, reason := partialTable.Quote("partial-model", on, tokens)
	if reason != ClassPriceMissing || noClass.Row != nil {
		t.Fatalf("class_price_missing: quote=%+v reason=%q", noClass, reason)
	}
}
