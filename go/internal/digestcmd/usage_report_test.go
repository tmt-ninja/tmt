package digestcmd

import (
	"bytes"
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

func TestUsageReportExplainPriceAcrossEffectiveDatesAndMissingCategories(t *testing.T) {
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
				"usdMicrosPerMillion": {"input": 1000000, "cachedInput": null, "cacheWrite": null, "output": null},
				"source": "https://example.com/pricing",
				"asOf": "2026-12-18"
			}
		]
	}`))
	if table == nil {
		t.Fatal("failed to parse test price table")
	}

	seatName := "worker"
	zero := uint64(0)
	history := usageHistory{
		Seats: []usageSeat{{
			Label:  UsageLabel{ID: "10000000-0000-4000-8000-000000000001", Name: &seatName},
			Totals: UsageTokens{Input: 3_000_000, Output: 3_000_000},
			Models: []usageModel{
				{ID: "gemini-4-argon", Tokens: UsageTokens{Input: 1_000_000, Output: 1_000_000}, Write: &zero},
				{ID: "partial-model", Tokens: UsageTokens{Input: 1_000_000, Output: 1_000_000}, Write: &zero},
				{ID: "unknown-model", Tokens: UsageTokens{Input: 1_000_000, Output: 1_000_000}, Write: &zero},
			},
			Coverage: usageCoverage{Complete: true},
		}},
	}

	before := uint64(time.Date(2026, 11, 30, 23, 59, 59, 0, time.UTC).UnixMilli())
	on := uint64(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).UnixMilli())

	for _, tc := range []struct {
		name              string
		now               uint64
		wantArgonMicros   uint64
		wantEffectiveFrom string
	}{
		{"before effectiveFrom", before, 12_000_000, "null"},
		{"on effectiveFrom", on, 24_000_000, "2026-12-01"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plain, _, failure := assembleUsage(history, table, tc.now, false)
			if failure != nil {
				t.Fatal(failure)
			}
			for _, m := range plain.Models {
				if m.PriceExplanation != nil {
					t.Fatalf("without --explain-price, %s had PriceExplanation %+v", m.ID, m.PriceExplanation)
				}
			}
			plainBytes, err := output.Marshal(plain)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(plainBytes, []byte("priceExplanation")) {
				t.Fatalf("without --explain-price, JSON contained priceExplanation: %s", plainBytes)
			}

			explained, _, failure := assembleUsage(history, table, tc.now, true)
			if failure != nil {
				t.Fatal(failure)
			}
			if len(explained.Models) != 3 {
				t.Fatalf("models = %+v", explained.Models)
			}

			argon := explained.Models[0]
			if argon.ID != "gemini-4-argon" || argon.Cost == nil || argon.Cost.Micros != tc.wantArgonMicros {
				t.Fatalf("argon cost = %+v, want %d", argon, tc.wantArgonMicros)
			}
			if argon.PriceExplanation == nil || argon.PriceExplanation.Row == nil || argon.PriceExplanation.Missing != "" ||
				argon.PriceExplanation.TableVersion != "2026-12-18" ||
				argon.PriceExplanation.Row.Model != "gemini-4-argon" ||
				argon.PriceExplanation.Row.Source != "https://ai.google.dev/gemini-api/docs/pricing" ||
				argon.PriceExplanation.Row.AsOf != "2026-11-27" {
				t.Fatalf("argon explanation = %+v", argon.PriceExplanation)
			}
			if tc.wantEffectiveFrom == "null" {
				if argon.PriceExplanation.Row.EffectiveFrom != nil {
					t.Fatalf("argon effectiveFrom = %q, want nil", *argon.PriceExplanation.Row.EffectiveFrom)
				}
			} else if argon.PriceExplanation.Row.EffectiveFrom == nil || *argon.PriceExplanation.Row.EffectiveFrom != tc.wantEffectiveFrom {
				t.Fatalf("argon effectiveFrom = %v, want %q", argon.PriceExplanation.Row.EffectiveFrom, tc.wantEffectiveFrom)
			}

			partial := explained.Models[1]
			if partial.ID != "partial-model" || partial.Cost != nil ||
				!reflect.DeepEqual(partial.Unavailable, []string{"class_price_missing"}) ||
				partial.PriceExplanation == nil || partial.PriceExplanation.Row != nil ||
				partial.PriceExplanation.Missing != "class_price_missing" ||
				partial.PriceExplanation.TableVersion != "2026-12-18" {
				t.Fatalf("partial-model = %+v", partial)
			}

			unknown := explained.Models[2]
			if unknown.ID != "unknown-model" || unknown.Cost != nil ||
				!reflect.DeepEqual(unknown.Unavailable, []string{"no_price"}) ||
				unknown.PriceExplanation == nil || unknown.PriceExplanation.Row != nil ||
				unknown.PriceExplanation.Missing != "no_price" ||
				unknown.PriceExplanation.TableVersion != "2026-12-18" {
				t.Fatalf("unknown-model = %+v", unknown)
			}

			text := string(formatUsagePriceExplanation(usageDocument{
				Usage:   explained,
				Pricing: pricing.Document{Version: "2026-12-18"},
			}))
			wantText := strings.Join([]string{
				"gemini-4-argon: modelId=gemini-4-argon effectiveFrom=" + tc.wantEffectiveFrom + " source=https://ai.google.dev/gemini-api/docs/pricing asOf=2026-11-27 tableVersion=2026-12-18",
				"partial-model: missing=class_price_missing tableVersion=2026-12-18",
				"unknown-model: missing=no_price tableVersion=2026-12-18",
				"",
			}, "\n")
			if text != wantText {
				t.Fatalf("text output:\n%s\nwant:\n%s", text, wantText)
			}
		})
	}
}
