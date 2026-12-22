package digestcmd

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest/pricing"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

const explainedPrices = `{"schema":"tmt-digest-pricing-v2","version":"2026-12-10","basis":"standard-list","models":[
{"modelId":"dated","effectiveFrom":"2026-11-01","usdMicrosPerMillion":{"input":1000000,"cachedInput":1000000,"cacheWrite":1000000,"output":1000000},"source":"https://example.org/old","asOf":"2026-11-02"},
{"modelId":"dated","effectiveFrom":"2026-12-01","usdMicrosPerMillion":{"input":3000000,"cachedInput":3000000,"cacheWrite":3000000,"output":3000000},"source":"https://example.org/new","asOf":"2026-12-03"},
{"modelId":"no-output-rate","effectiveFrom":null,"usdMicrosPerMillion":{"input":1000000,"cachedInput":null,"cacheWrite":null,"output":null},"source":"https://example.org/partial","asOf":"2026-12-04"}]}`

func usageSeatOf(id string, models ...usageModel) usageSeat {
	seat := usageSeat{Label: UsageLabel{ID: id}, Models: models}
	for _, model := range models {
		seat.Totals, _ = seat.Totals.add(model.Tokens)
	}
	return seat
}

func TestPriceExplanationNamesTheRowThatPricedEachModel(t *testing.T) {
	table := pricing.Parse([]byte(explainedPrices))
	if table == nil {
		t.Fatal("invalid price fixture")
	}
	writes := uint64(0)
	history := usageHistory{Seats: []usageSeat{
		usageSeatOf("one", usageModel{ID: "dated", Tokens: UsageTokens{Input: 1_000_000}, Write: &writes},
			usageModel{ID: "no-output-rate", Tokens: UsageTokens{Input: 10, Output: 5}, Write: &writes}),
		usageSeatOf("two", usageModel{ID: "dated", Tokens: UsageTokens{Input: 1_000_000}, Write: &writes},
			usageModel{ID: "unlisted", Tokens: UsageTokens{Input: 10}, Write: &writes}),
	}}
	const missing = `,{"modelId":"no-output-rate","rows":[],"costUnavailable":["class_price_missing"]},` +
		`{"modelId":"unlisted","rows":[],"costUnavailable":["no_price"]}]`
	for _, test := range []struct {
		at, dated string
		micros    uint64
	}{
		{"2026-10-31T23:59:59.999Z", `"rows":[],"costUnavailable":["no_price"]}`, 0},
		{"2026-11-30T23:59:59.999Z", `"rows":[{"effectiveFrom":"2026-11-01","source":"https://example.org/old","asOf":"2026-11-02","pricingVersion":"2026-12-10"}],"costUnavailable":[]}`, 2_000_000},
		{"2026-12-01T00:00:00Z", `"rows":[{"effectiveFrom":"2026-12-01","source":"https://example.org/new","asOf":"2026-12-03","pricingVersion":"2026-12-10"}],"costUnavailable":[]}`, 6_000_000},
	} {
		t.Run(test.at, func(t *testing.T) {
			at, err := time.Parse(time.RFC3339Nano, test.at)
			if err != nil {
				t.Fatal(err)
			}
			prices := usagePricer{table: table, explained: map[string]*priceUse{}}
			section, _, failure := assembleUsage(history, prices, uint64(at.UnixMilli()))
			if failure != nil {
				t.Fatal(failure)
			}
			got, err := output.Marshal(prices.explanation())
			if want := `[{"modelId":"dated",` + test.dated + missing; err != nil || string(got) != want {
				t.Fatalf("explanation = %s, %v\nwant %s", got, err, want)
			}
			cost := section.Models[0].Cost
			if (test.micros == 0) != (cost == nil) || (cost != nil && cost.Micros != test.micros) {
				t.Fatalf("dated cost = %+v, want %d", cost, test.micros)
			}
			for _, model := range section.Models[1:] {
				if model.Cost != nil {
					t.Fatalf("%s has a cost: %+v", model.ID, model.Cost)
				}
			}
			plain, _, failure := assembleUsage(history, usagePricer{table: table}, uint64(at.UnixMilli()))
			if failure != nil || !reflect.DeepEqual(plain, section) {
				t.Fatalf("explaining prices changed the report: %v", failure)
			}
		})
	}
}

func TestPriceExplanationListsBothRowsOfASpendAcrossAPriceChange(t *testing.T) {
	data, err := os.ReadFile("../../../extensions/tmt-digest/contracts/vectors/usage-report-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Cases []struct {
			IDs       []string          `json:"ids"`
			Requested *uint64           `json:"requestedFromMs"`
			To        uint64            `json:"toMs"`
			Answers   []json.RawMessage `json:"answers"`
			Expected  json.RawMessage   `json:"expected"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	vector := vectors.Cases[len(vectors.Cases)-1]
	if vector.Requested == nil {
		t.Fatal("the last vector is not the spend case")
	}
	prices := usagePricer{table: pricing.BuiltIn(), explained: map[string]*priceUse{}}
	plan := planUsageSpend(*vector.Requested, vector.To, prices.table)
	var answers []*usageHistoryWire
	for _, raw := range vector.Answers {
		answer, failure := readUsageHistory(raw, vector.IDs)
		if failure != nil {
			t.Fatal(failure)
		}
		answers = append(answers, answer)
	}
	evidence, failure := plan.read(answers, plan.requests(), len(vector.IDs))
	if failure != nil {
		t.Fatal(failure)
	}
	assertUsageJSON(t, plan.report(evidence, nil, prices), vector.Expected)
	for _, model := range prices.explanation() {
		if model.Model != "gemini-4-argon" {
			continue
		}
		if len(model.Rows) != 2 || model.Rows[0].Effective != nil || model.Rows[1].start() != "2026-12-01" || len(model.Unavailable) != 0 {
			t.Fatalf("gemini-4-argon = %+v", model)
		}
		return
	}
	t.Fatal("gemini-4-argon has no explanation")
}

func TestPriceExplanationText(t *testing.T) {
	start := "2026-12-01"
	document := usageDocument{Pricing: pricing.Document{Version: "2026-12-10"}, PriceExplanation: []priceExplanation{
		{Model: "dated", Rows: []priceRowUse{{nil, "https://example.org/old", "2026-11-02", "2026-12-10"},
			{&start, "https://example.org/new", "2026-12-03", "2026-12-10"}}, Unavailable: []string{}},
		{Model: "unlisted", Rows: []priceRowUse{}, Unavailable: []string{"no_price"}},
	}, Warnings: []usageWarning{{"exchange", "FLOW", "no flow"}, {"usage", "READ", "batch unread"}}}
	width := 20
	got, failure := usagePriceText(document, clistyle.Terminal{Width: &width})
	want := "PRICES USED 2\n" +
		"  dated     no start date              as of 2026-11-02  table 2026-12-10  https://example.org/old\n" +
		"  dated     effective from 2026-12-01  as of 2026-12-03  table 2026-12-10  https://example.org/new\n" +
		"  unlisted  no_price                                     table 2026-12-10\n" +
		"warning: usage: batch unread (READ)\n"
	if failure != nil || string(got) != want {
		t.Fatalf("text = %v\n%s\nwant\n%s", failure, got, want)
	}
	document.PriceExplanation, document.Warnings = nil, nil
	if got, failure = usagePriceText(document, clistyle.Terminal{}); failure != nil || !strings.Contains(string(got), "No model usage to price") {
		t.Fatalf("empty text = %q, %v", got, failure)
	}
}
