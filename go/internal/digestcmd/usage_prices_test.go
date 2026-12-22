package digestcmd

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest/pricing"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

const explainTable = `{"schema":"tmt-digest-pricing-v2","version":"2026-06-10","basis":"standard-list","models":[
{"modelId":"dated","effectiveFrom":null,"usdMicrosPerMillion":{"input":1000000,"cachedInput":null,"cacheWrite":1000000,"output":null},"source":"https://example.com/old","asOf":"2026-06-01"},
{"modelId":"dated","effectiveFrom":"2026-06-05","usdMicrosPerMillion":{"input":3000000,"cachedInput":null,"cacheWrite":3000000,"output":null},"source":"https://example.com/new","asOf":"2026-06-02"},
{"modelId":"later","effectiveFrom":"2026-06-05","usdMicrosPerMillion":{"input":3000000,"cachedInput":null,"cacheWrite":3000000,"output":null},"source":"https://example.com/later","asOf":"2026-06-02"}]}`

func explainTestTable(t *testing.T) *pricing.Table {
	t.Helper()
	table := pricing.Parse([]byte(explainTable))
	if table == nil {
		t.Fatal("test price table is invalid")
	}
	return table
}

func explainedUsage(t *testing.T, table *pricing.Table, at uint64, models ...usageModel) usageDocument {
	t.Helper()
	seat := usageSeat{Label: UsageLabel{ID: "10000000-0000-4000-8000-000000000001"}, Models: models}
	for _, model := range models {
		seat.Totals, _ = seat.Totals.add(model.Tokens)
	}
	section, _, failure := assembleUsage(usageHistory{Seats: []usageSeat{seat}}, table, at)
	if failure != nil {
		t.Fatal(failure)
	}
	document := usageDocument{Usage: section}
	document.Explanation = explainPrices(document)
	return document
}

func TestExplainPriceNamesTheRowThatPricedEachSideOfARateStart(t *testing.T) {
	table := explainTestTable(t)
	start := uint64(time.Date(2026, 6, 5, 0, 0, 0, 0, time.UTC).UnixMilli())
	write, effective := uint64(0), "2026-06-05"
	model := usageModel{ID: "dated", Tokens: UsageTokens{Input: 1_000_000}, Write: &write}
	for _, test := range []struct {
		name string
		at   uint64
		cost uint64
		row  explainedRow
	}{
		{"before", start - 1, 1_000_000, explainedRow{"dated", nil, "https://example.com/old", "2026-06-01", "2026-06-10"}},
		{"on", start, 3_000_000, explainedRow{"dated", &effective, "https://example.com/new", "2026-06-02", "2026-06-10"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			document := explainedUsage(t, table, test.at, model)
			if cost := document.Usage.Models[0].Cost; cost == nil || cost.Micros != test.cost {
				t.Fatalf("cost = %+v, want %d", cost, test.cost)
			}
			want := []explainedModel{{"dated", []explainedRow{test.row}, []string{}}}
			if !reflect.DeepEqual(document.Explanation.Usage, want) {
				t.Fatalf("explanation = %+v, want %+v", document.Explanation.Usage, want)
			}
		})
	}
}

func TestExplainPriceNamesTheMissingCategory(t *testing.T) {
	before := uint64(time.Date(2026, 6, 4, 0, 0, 0, 0, time.UTC).UnixMilli())
	document := explainedUsage(t, explainTestTable(t), before,
		usageModel{ID: "dated", Tokens: UsageTokens{Input: 10, Output: 10}},
		usageModel{ID: "dated-2", Tokens: UsageTokens{Input: 10}},
		usageModel{ID: "later", Tokens: UsageTokens{Input: 10}})
	body, err := output.Marshal(document.Explanation)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"usage":[{"modelId":"dated","rows":[],"missing":["class_price_missing"]},` +
		`{"modelId":"dated-2","rows":[],"missing":["no_price"]},{"modelId":"later","rows":[],"missing":["no_price"]}]}`
	if string(body) != want {
		t.Fatalf("explanation = %s, want %s", body, want)
	}
	for _, model := range document.Usage.Models {
		if model.Cost != nil {
			t.Errorf("%s has a cost without a price: %+v", model.ID, *model.Cost)
		}
	}
}

func TestExplainPriceCoversEverySpendSegment(t *testing.T) {
	data, err := os.ReadFile("../../../extensions/tmt-digest/contracts/vectors/usage-report-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Cases []struct {
			Requested *uint64           `json:"requestedFromMs"`
			To        uint64            `json:"toMs"`
			IDs       []string          `json:"ids"`
			Answers   []json.RawMessage `json:"answers"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	vector := vectors.Cases[len(vectors.Cases)-1]
	if vector.Requested == nil {
		t.Fatal("the last vector is not the spend case")
	}
	table := pricing.BuiltIn()
	plan := planUsageSpend(*vector.Requested, vector.To, table)
	answers := make([]*usageHistoryWire, 0, len(vector.Answers))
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
	spend := explainPrices(usageDocument{Spend: plan.report(evidence, nil, table)}).Spend
	if len(spend) != 3 || spend[0].ID != "claude-opus-5-5" || spend[1].ID != "claude-x" || spend[2].ID != "gemini-4-argon" {
		t.Fatalf("explained spend models = %+v", spend)
	}
	if len(spend[1].Rows) != 0 || !reflect.DeepEqual(spend[1].Missing, []string{"no_price"}) {
		t.Errorf("unpriced spend model = %+v", spend[1])
	}
	rows := spend[2].Rows
	if len(rows) != 2 || rows[0].EffectiveFrom != nil || rows[1].EffectiveFrom == nil || *rows[1].EffectiveFrom != "2026-12-01" || len(spend[2].Missing) != 0 {
		t.Errorf("spend across a rate start = %+v", spend[2])
	}
}

func TestExplainPriceText(t *testing.T) {
	at := uint64(time.Date(2026, 6, 5, 0, 0, 0, 0, time.UTC).UnixMilli())
	document := explainedUsage(t, explainTestTable(t), at,
		usageModel{ID: "dated", Tokens: UsageTokens{Input: 10}}, usageModel{ID: "new\x1b[2J", Tokens: UsageTokens{Input: 10}})
	document.Pricing = pricing.Document{Version: "2026-06-10", Origin: "cached"}
	document.warn("exchange", &operationError{"FLOW", "not about prices"})
	document.warn("usage", &operationError{"READ", "history failed"})
	const want = `Price table 2026-06-10 (cached)

Usage
  dated
    price row dated, effectiveFrom 2026-06-05, asOf 2026-06-02, table 2026-06-10
      source https://example.com/new
  new\u{1b}[2J
    missing: no_price

Warning (usage): history failed (READ)
`
	if got := string(document.explanationText()); got != want {
		t.Fatalf("text = %s\nwant %s", got, want)
	}
}

func TestExplainPriceLeavesOtherOutputUnchanged(t *testing.T) {
	document := explainedUsage(t, explainTestTable(t), 7, usageModel{ID: "dated", Tokens: UsageTokens{Input: 10}})
	explained, err := output.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	explanation, err := output.Marshal(document.Explanation)
	if err != nil {
		t.Fatal(err)
	}
	document.Explanation = nil
	plain, err := output.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.TrimSuffix(string(plain), "}") + `,"priceExplanation":` + string(explanation) + "}"
	if string(explained) != want {
		t.Fatalf("explained document = %s, want %s", explained, want)
	}
}

func TestExplainPriceGrammar(t *testing.T) {
	for _, args := range [][]string{
		{"usage", "report", "--explain-price"}, {"usage", "report", "--explain-price", "--json"},
		{"usage", "report", "--from", "2026-12-01T00:00:00Z", "--explain-price"},
	} {
		if got, err := parse(args); err != nil || got.route != reportRoute || !got.has("explain-price") {
			t.Errorf("parse(%q) = %+v, %v", args, got, err)
		}
	}
	for _, args := range [][]string{
		{"usage", "report", "--explain-price", "--csv", "usage"}, {"usage", "report", "--explain-price=yes"},
		{"status", "--json", "--explain-price"}, {"usage", "report"},
	} {
		if _, err := parse(args); err == nil {
			t.Errorf("parse(%q) admitted invalid arguments", args)
		}
	}
}
