package digestcmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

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
				assertUsageJSON(t, plan.report(evidence, nil, usagePricer{table: prices.Table}), vector.Expected)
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
			section, lines, failure := assembleUsage(history, usagePricer{table: prices.Table}, vector.Observed)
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
