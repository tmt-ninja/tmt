package digestcmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest/pricing"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

func TestDigestUsageAgainstFrozenContractVectors(t *testing.T) {
	path := filepath.Join("..", "..", "..", "extensions", "tmt-digest", "contracts", "vectors", "usage-report-v1.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Cases []struct {
			Name      string            `json:"name"`
			Observed  uint64            `json:"asOfMs"`
			Since     string            `json:"since"`
			Labels    []UsageLabel      `json:"labels"`
			IDs       []string          `json:"ids"`
			Totals    json.RawMessage   `json:"totals"`
			Series    json.RawMessage   `json:"series"`
			Flow      json.RawMessage   `json:"flow"`
			Expected  json.RawMessage   `json:"expected"`
			CSV       map[string]string `json:"csv"`
			Requested *uint64           `json:"requestedFromMs"`
			To        uint64            `json:"toMs"`
			Requests  []struct {
				Windows []uint64 `json:"windowsMs"`
				Buckets uint64   `json:"maxBuckets"`
			} `json:"requests"`
			Answers []json.RawMessage `json:"answers"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &vectors); err != nil || len(vectors.Cases) != 4 {
		t.Fatalf("invalid vectors: %v, %d cases", err, len(vectors.Cases))
	}
	prices := pricing.ReadOnly(t.TempDir())
	for _, vector := range vectors.Cases {
		t.Run(vector.Name, func(t *testing.T) {
			if vector.Requested != nil {
				plan := planUsageSpend(*vector.Requested, vector.To, prices.Table)
				requests := plan.requests()
				if len(vector.Requests) != len(requests) {
					t.Fatalf("spend requests = %+v, want %+v", requests, vector.Requests)
				}
				for i, request := range requests {
					want := vector.Requests[i]
					if !reflect.DeepEqual(request.windows, want.Windows) || request.buckets != want.Buckets {
						t.Fatalf("spend request %d = %+v, want %+v", i, request, want)
					}
				}
				answers := make([]*usageHistoryWire, 0, len(vector.Answers))
				for _, raw := range vector.Answers {
					answer, failure := readUsageHistory(raw, vector.IDs)
					if failure != nil {
						t.Fatal(failure)
					}
					answers = append(answers, answer)
				}
				evidence, failure := plan.read(answers, requests, len(vector.IDs))
				if failure != nil {
					t.Fatal(failure)
				}
				assertUsageJSON(t, plan.report(evidence, nil, prices.Table), vector.Expected)
				return
			}
			labels := make(map[string]UsageLabel)
			for _, label := range vector.Labels {
				labels[label.ID] = label
			}
			for _, id := range vector.IDs {
				if _, exists := labels[id]; !exists {
					labels[id] = UsageLabel{ID: id}
				}
			}
			totals, failure := readUsageHistory(vector.Totals, vector.IDs)
			if failure != nil {
				t.Fatal(failure)
			}
			series, failure := readUsageHistory(vector.Series, vector.IDs)
			if failure != nil {
				t.Fatal(failure)
			}
			history, failure := joinUsageHistory(totals, series, labels)
			if failure != nil {
				t.Fatal(failure)
			}
			section, lines, failure := assembleUsage(history, prices.Table, vector.Observed, false)
			if failure != nil {
				t.Fatal(failure)
			}
			flow, failure := readFlow(vector.Flow)
			if failure != nil {
				t.Fatal(failure)
			}
			exchange, failure := flow.report(labels)
			if failure != nil {
				t.Fatal(failure)
			}
			limits, unavailable := assembleUsageLimits(history.Seats, nil, lines, vector.Observed)
			if vector.Name == "a sleeping-host hour next to a measured-zero hour" {
				assertUsageJSON(t, struct {
					Series []usagePoint `json:"series"`
				}{section.Seats[0].Series}, vector.Expected)
				return
			}
			document := usageDocument{Version: 1, Observed: vector.Observed, Since: &vector.Since, Window: history.Window,
				Usage: section, Limits: limits, LimitsUnavailable: unavailable, Credits: assembleUsageCredits(history.Seats),
				Exchange: exchange, Warnings: []usageWarning{}, Pricing: prices.Document()}
			assertUsageJSON(t, document, vector.Expected)
			for mode, want := range vector.CSV {
				got, failure := usageCSV(document, mode)
				if failure != nil || string(got) != want {
					t.Fatalf("%s CSV = %q, %v, want %q", mode, got, failure, want)
				}
			}
		})
	}
}

func assertUsageJSON(t *testing.T, value any, expected []byte) {
	t.Helper()
	body, err := output.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var actual, want map[string]any
	if err := json.Unmarshal(body, &actual); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(expected, &want); err != nil {
		t.Fatal(err)
	}
	for key, field := range want {
		if !reflect.DeepEqual(actual[key], field) {
			gotJSON, _ := json.Marshal(actual[key])
			wantJSON, _ := json.Marshal(field)
			t.Errorf("field %s = %s, want %s", key, gotJSON, wantJSON)
		}
		delete(actual, key)
	}
	for key := range actual {
		t.Errorf("unexpected field %s", key)
	}
}

func TestDigestUsageExplainPrice(t *testing.T) {
	table := pricing.Parse([]byte(`{
		"schema": "tmt-digest-pricing-v2",
		"version": "2026-12-18",
		"basis": "standard-list",
		"models": [
			{
				"modelId": "gemini-4-argon",
				"effectiveFrom": null,
				"usdMicrosPerMillion": {"input": 2000000, "cachedInput": 100000, "cacheWrite": 2000000, "output": 10000000},
				"source": "https://ai.google.dev/gemini-api/docs/pricing",
				"asOf": "2026-11-27"
			},
			{
				"modelId": "gemini-4-argon",
				"effectiveFrom": "2026-12-01",
				"usdMicrosPerMillion": {"input": 4000000, "cachedInput": 200000, "cacheWrite": 4000000, "output": 20000000},
				"source": "https://ai.google.dev/gemini-api/docs/pricing",
				"asOf": "2026-11-27"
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
	if table == nil {
		t.Fatal("failed to parse test pricing table")
	}
	zero := uint64(0)
	seatAName, seatBName := "seat-a", "seat-b"
	history := usageHistory{
		Window: &usageWindow{From: 1, To: 2},
		Seats: []usageSeat{
			{
				Label: UsageLabel{ID: "10000000-0000-4000-8000-000000000001", Name: &seatAName},
				Models: []usageModel{
					{ID: "gemini-4-argon", Tokens: UsageTokens{Input: 1_000_000, Output: 1_000_000}, Write: &zero},
					{ID: "partial-model", Tokens: UsageTokens{Input: 1_000_000, Output: 0}, Write: &zero},
					{ID: "unknown-model", Tokens: UsageTokens{Input: 500_000, Output: 500_000}, Write: &zero},
				},
			},
			{
				Label: UsageLabel{ID: "10000000-0000-4000-8000-000000000002", Name: &seatBName},
				Models: []usageModel{
					// Second seat supplies output tokens so partial-model fails with class_price_missing.
					{ID: "partial-model", Tokens: UsageTokens{Input: 1_000_000, Output: 100_000}, Write: &zero},
				},
			},
		},
	}

	before := uint64(time.Date(2026, 11, 30, 23, 59, 59, 0, time.UTC).UnixMilli())
	on := uint64(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).UnixMilli())

	// Without explainPrice, no priceExplanation field is emitted.
	plain, _, failure := assembleUsage(history, table, before, false)
	if failure != nil {
		t.Fatal(failure)
	}
	rawPlain, err := output.Marshal(plain)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawPlain), "priceExplanation") {
		t.Fatalf("unexpected priceExplanation without flag: %s", rawPlain)
	}

	// Before 2026-12-01, gemini-4-argon uses the null-effectiveFrom row ($12 total for 1M in + 1M out).
	secBefore, _, failure := assembleUsage(history, table, before, true)
	if failure != nil {
		t.Fatal(failure)
	}
	byIDBefore := make(map[string]usageModelReport, len(secBefore.Models))
	for _, m := range secBefore.Models {
		byIDBefore[m.ID] = m
	}
	argonBefore := byIDBefore["gemini-4-argon"]
	if argonBefore.Cost == nil || argonBefore.Cost.Micros != 12_000_000 || argonBefore.PriceExplanation == nil ||
		argonBefore.PriceExplanation.EffectiveFrom != nil || argonBefore.PriceExplanation.PricingVersion != "2026-12-18" ||
		argonBefore.PriceExplanation.Model == nil || *argonBefore.PriceExplanation.Model != "gemini-4-argon" ||
		argonBefore.PriceExplanation.Source == nil || *argonBefore.PriceExplanation.Source != "https://ai.google.dev/gemini-api/docs/pricing" ||
		argonBefore.PriceExplanation.AsOf == nil || *argonBefore.PriceExplanation.AsOf != "2026-11-27" ||
		argonBefore.PriceExplanation.Reason != nil {
		t.Fatalf("gemini-4-argon before date = %+v, exp = %+v", argonBefore, argonBefore.PriceExplanation)
	}
	partial := byIDBefore["partial-model"]
	if partial.Cost != nil || !reflect.DeepEqual(partial.Unavailable, []string{"class_price_missing"}) ||
		partial.PriceExplanation == nil || partial.PriceExplanation.Model == nil || *partial.PriceExplanation.Model != "partial-model" ||
		partial.PriceExplanation.Reason == nil || *partial.PriceExplanation.Reason != "class_price_missing" {
		t.Fatalf("partial-model = %+v, exp = %+v", partial, partial.PriceExplanation)
	}
	unknown := byIDBefore["unknown-model"]
	if unknown.Cost != nil || !reflect.DeepEqual(unknown.Unavailable, []string{"no_price"}) ||
		unknown.PriceExplanation == nil || unknown.PriceExplanation.Model != nil ||
		unknown.PriceExplanation.EffectiveFrom != nil || unknown.PriceExplanation.Source != nil || unknown.PriceExplanation.AsOf != nil ||
		unknown.PriceExplanation.PricingVersion != "2026-12-18" ||
		unknown.PriceExplanation.Reason == nil || *unknown.PriceExplanation.Reason != "no_price" {
		t.Fatalf("unknown-model = %+v, exp = %+v", unknown, unknown.PriceExplanation)
	}

	// On 2026-12-01, gemini-4-argon switches to the dated row ($24 total for 1M in + 1M out).
	secOn, _, failure := assembleUsage(history, table, on, true)
	if failure != nil {
		t.Fatal(failure)
	}
	var argonOn usageModelReport
	for _, m := range secOn.Models {
		if m.ID == "gemini-4-argon" {
			argonOn = m
		}
	}
	if argonOn.Cost == nil || argonOn.Cost.Micros != 24_000_000 || argonOn.PriceExplanation == nil ||
		argonOn.PriceExplanation.EffectiveFrom == nil || *argonOn.PriceExplanation.EffectiveFrom != "2026-12-01" ||
		argonOn.PriceExplanation.PricingVersion != "2026-12-18" {
		t.Fatalf("gemini-4-argon on date = %+v, exp = %+v", argonOn, argonOn.PriceExplanation)
	}
	rawArgon, err := output.Marshal(argonOn.PriceExplanation)
	if err != nil {
		t.Fatal(err)
	}
	const wantArgonJSON = `{"pricingVersion":"2026-12-18","modelId":"gemini-4-argon","effectiveFrom":"2026-12-01","source":"https://ai.google.dev/gemini-api/docs/pricing","asOf":"2026-11-27","reason":null}`
	if string(rawArgon) != wantArgonJSON {
		t.Fatalf("argon priceExplanation JSON = %s, want %s", rawArgon, wantArgonJSON)
	}

	doc := usageDocument{
		Version: 1,
		Usage:   secOn,
		Pricing: pricing.Document{Version: "2026-12-18", Origin: "built-in"},
	}
	wantText := strings.Join([]string{
		"Pricing table version: 2026-12-18 (built-in)",
		"gemini-4-argon: modelId=gemini-4-argon effectiveFrom=2026-12-01 source=https://ai.google.dev/gemini-api/docs/pricing asOf=2026-11-27 version=2026-12-18",
		"partial-model: missing=class_price_missing modelId=partial-model effectiveFrom=null source=https://example.com/partial asOf=2026-12-18 version=2026-12-18",
		"unknown-model: missing=no_price version=2026-12-18",
		"",
	}, "\n")
	if got := string(formatPriceExplanations(doc)); got != wantText {
		t.Fatalf("text output =\n%s\nwant\n%s", got, wantText)
	}

	emptyText := string(formatPriceExplanations(usageDocument{
		Version: 1,
		Pricing: pricing.Document{Version: "2026-12-18", Origin: "built-in"},
	}))
	if emptyText != "Pricing table version: 2026-12-18 (built-in)\nNo models attributed.\n" {
		t.Fatalf("empty text output = %q", emptyText)
	}
}
