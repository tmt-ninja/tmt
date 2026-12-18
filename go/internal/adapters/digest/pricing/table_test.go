package pricing

import (
	"bytes"
	"os"
	"testing"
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
