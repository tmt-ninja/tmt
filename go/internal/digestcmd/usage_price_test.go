package digestcmd

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest/pricing"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

const explainTable = `{"schema":"tmt-digest-pricing-v2","version":"2026-12-21","basis":"standard-list","models":[
 {"modelId":"two-rows","effectiveFrom":null,"usdMicrosPerMillion":{"input":1000000,"cachedInput":null,"cacheWrite":1000000,"output":null},"source":"https://example.com/old","asOf":"2026-12-01"},
 {"modelId":"two-rows","effectiveFrom":"2026-12-20","usdMicrosPerMillion":{"input":3000000,"cachedInput":null,"cacheWrite":3000000,"output":null},"source":"https://example.com/new","asOf":"2026-12-19"},
 {"modelId":"no-output","effectiveFrom":null,"usdMicrosPerMillion":{"input":1000000,"cachedInput":null,"cacheWrite":1000000,"output":null},"source":"https://example.com/partial","asOf":"2026-12-01"}
]}`

func explainedUsage(t *testing.T, at time.Time) usageSection {
	t.Helper()
	table := pricing.Parse([]byte(explainTable))
	if table == nil {
		t.Fatal("invalid price table")
	}
	writes := uint64(0)
	model := func(id string, output uint64) usageModel {
		return usageModel{ID: id, Tokens: UsageTokens{Input: 1_000_000, Output: output}, Write: &writes}
	}
	models := []usageModel{model("codex-auto-review", 1), model("mystery\x1b[2J", 0), model("no-output", 1), model("two-rows", 0)}
	seat := usageSeat{Label: UsageLabel{ID: "seat"}, Models: models,
		Totals: UsageTokens{Input: 4_000_000, Output: 2}}
	section, _, failure := assembleUsage(usageHistory{Seats: []usageSeat{seat}}, table, uint64(at.UnixMilli()))
	if failure != nil {
		t.Fatal(failure)
	}
	return section
}

func TestDigestUsageExplainsTheRowThatPricedEachModel(t *testing.T) {
	change := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name, from, source, asOf string
		at                       time.Time
		micros                   uint64
	}{
		{"before", "null", "https://example.com/old", "2026-12-01", change.Add(-time.Millisecond), 1_000_000},
		{"on the date", `"2026-12-20"`, "https://example.com/new", "2026-12-19", change, 3_000_000},
	} {
		t.Run(test.name, func(t *testing.T) {
			section := explainedUsage(t, test.at)
			plain, err := output.Marshal(section)
			if err != nil || strings.Contains(string(plain), "priceRow") || strings.Contains(string(plain), "priceMissing") {
				t.Fatalf("unexplained report = %s, %v", plain, err)
			}
			section.explainPrices()
			body, err := output.Marshal(section.Models)
			if err != nil {
				t.Fatal(err)
			}
			var models []map[string]json.RawMessage
			if err := json.Unmarshal(body, &models); err != nil || len(models) != 4 {
				t.Fatalf("models = %s, %v", body, err)
			}
			want := []struct{ row, missing string }{
				{`{"modelId":"codex-auto-review","effectiveFrom":null,"source":"https://github.com/tmt-ninja/tmt/blob/main/extensions/tmt-digest/contracts/digest-v1.md#unbilled-models","asOf":"2026-12-21","pricingVersion":"2026-12-21"}`, ""},
				{"", `["no_price"]`},
				{"", `["class_price_missing"]`},
				{`{"modelId":"two-rows","effectiveFrom":` + test.from + `,"source":"` + test.source + `","asOf":"` + test.asOf + `","pricingVersion":"2026-12-21"}`, ""},
			}
			for i, model := range models {
				if string(model["priceRow"]) != want[i].row || string(model["priceMissing"]) != want[i].missing {
					t.Errorf("model %d: row %s, missing %s, want %+v", i, model["priceRow"], model["priceMissing"], want[i])
				}
			}
			if cost := section.Models[1].Cost; cost != nil {
				t.Errorf("unknown model was priced: %+v", cost)
			}
			if cost := section.Models[3].Cost; cost == nil || cost.Micros != test.micros {
				t.Errorf("cost = %+v, want %d from the explained row", cost, test.micros)
			}
		})
	}
}

func TestDigestUsagePriceText(t *testing.T) {
	section := explainedUsage(t, time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC))
	section.explainPrices()
	section.Unavailable = []usageUnavailable{{UsageLabel: UsageLabel{ID: "lost"}, Reason: "read_failed"}}
	document := usageDocument{Usage: section, Pricing: pricing.Document{Origin: "built-in"}, Warnings: []usageWarning{
		{"usage", "CORE_TIMEOUT", "Core timed out"}, {"exchange", "OTHER", "not about usage"},
	}}
	want := "Price rows (list price, built-in table)\n" +
		"codex-auto-review: row codex-auto-review, effective from any date, as of 2026-12-21, table 2026-12-21\n" +
		"  source https://github.com/tmt-ninja/tmt/blob/main/extensions/tmt-digest/contracts/digest-v1.md#unbilled-models\n" +
		"mystery\\u{1b}[2J: no_price\n" +
		"no-output: class_price_missing\n" +
		"two-rows: row two-rows, effective from 2026-12-20, as of 2026-12-19, table 2026-12-21\n" +
		"  source https://example.com/new\n" +
		"not read: lost\n" +
		"warning: Core timed out (CORE_TIMEOUT)\n"
	if got := string(usagePriceText(document)); got != want {
		t.Fatalf("price text = %q, want %q", got, want)
	}
}
