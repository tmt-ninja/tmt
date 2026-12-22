package digestcmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest/pricing"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

const priceSeat = "10000000-0000-4000-8000-000000000001"

// priceFixtureRoot caches a table with a dated model and a model that
// publishes no cached-input rate.
func priceFixtureRoot(t *testing.T) string {
	t.Helper()
	row := func(model, start, input, cached string) string {
		return `{"modelId":"` + model + `","effectiveFrom":` + start + `,"usdMicrosPerMillion":{"input":` + input +
			`,"cachedInput":` + cached + `,"cacheWrite":1000000,"output":0},"source":"https://example.test/` + model + `","asOf":"2026-11-27"}`
	}
	file := `{"schema":"tmt-digest-pricing-v2","version":"2099-01-01","basis":"standard-list","models":[` + strings.Join([]string{
		row("gemini-dated", "null", "1000000", "0"),
		row("gemini-dated", `"2026-12-01"`, "4000000", "0"),
		row("gemini-nocache", "null", "1000000", "null"),
	}, ",") + `]}`
	root := t.TempDir()
	directory := filepath.Join(root, "digest", "pricing")
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	state := `{"version":2,"attemptedAtMs":1,"fetchedAtMs":1,"file":` + file + `}`
	if err := os.WriteFile(filepath.Join(directory, "fetched-v1.json"), []byte(state), 0600); err != nil {
		t.Fatal(err)
	}
	return root
}

// priceCore is a Core with one seat whose every window holds one input token
// per elapsed second for each model, so a longer window always holds more.
func priceCore(t *testing.T, root string, now uint64, readable bool) coreClient {
	t.Helper()
	answer := func(body string) (*invoke.Output, *invoke.Error) {
		return &invoke.Output{Stdout: []byte(body)}, nil
	}
	refuse := func() (*invoke.Output, *invoke.Error) {
		return &invoke.Output{Status: invoke.ExitStatus{Code: 1}, Stdout: []byte(`{"error":{"code":"STORAGE_BUSY","message":"Busy"}}`)}, nil
	}
	return coreClient{program: "fake-core", run: func(spec invoke.Request, _ func() bool) (*invoke.Output, *invoke.Error) {
		switch spec.Args[0] {
		case "identity":
			return answer(`{"identities":[{"id":"` + priceSeat + `","name":"seat"}]}`)
		case "x":
			return refuse()
		}
		var request struct {
			Operation string `json:"operation"`
			Input     struct {
				Windows []uint64 `json:"windowsMs"`
				Through *uint64  `json:"throughMs"`
				From    uint64   `json:"fromMs"`
			} `json:"input"`
		}
		if err := json.Unmarshal(spec.Input, &request); err != nil {
			t.Fatal(err)
		}
		switch request.Operation {
		case "storage.root":
			return answer(`{"dataRoot":` + strconv.Quote(root) + `}`)
		case "consumption.limits":
			return answer(`{"accounts":[]}`)
		case "consumption.retired":
			return answer(fmt.Sprintf(`{"identityIds":[],"fromMs":%d,"truncated":false}`, request.Input.From))
		case "consumption.history":
		default:
			t.Fatalf("unexpected operation %q", request.Operation)
		}
		if !readable {
			return refuse()
		}
		to := now
		if request.Input.Through != nil {
			to = *request.Input.Through
		}
		to -= to % usageSlot
		windows := make([]string, 0, len(request.Input.Windows))
		for _, length := range request.Input.Windows {
			tokens := length / 1000
			models := fmt.Sprintf(`[{"modelId":"gemini-dated","inputTokens":%[1]d,"outputTokens":0,"cachedInputTokens":0,"cacheWriteTokens":0},`+
				`{"modelId":"gemini-nocache","inputTokens":%[1]d,"outputTokens":0,"cachedInputTokens":%[1]d,"cacheWriteTokens":0},`+
				`{"modelId":"gemini-unknown","inputTokens":%[1]d,"outputTokens":0,"cachedInputTokens":0,"cacheWriteTokens":0}]`, tokens)
			windows = append(windows, fmt.Sprintf(`{"windowMs":%[1]d,"fromMs":%[2]d,"toMs":%[3]d,"availableFromMs":%[2]d,"retainedFromMs":%[2]d,`+
				`"buckets":[{"fromMs":%[2]d,"toMs":%[3]d,"coveredMs":%[1]d,"complete":true,"inputTokens":%[4]d,"outputTokens":0,"cachedInputTokens":%[5]d,"byModel":%[6]s}]}`,
				length, to-length, to, 3*tokens, tokens, models))
		}
		return answer(`{"identities":[{"id":"` + priceSeat + `","found":true,"windows":[` + strings.Join(windows, ",") + `]}]}`)
	}}
}

func priceReport(t *testing.T, root string, at time.Time, readable bool, args ...string) string {
	t.Helper()
	selected, err := parse(append([]string{"usage", "report"}, args...))
	if err != nil {
		t.Fatal(err)
	}
	span, failure := selectUsageSpan(selected, at)
	if failure != nil {
		t.Fatal(failure)
	}
	form := usageOutput{json: selected.has("json")}
	if selected.has("explain-price") {
		form.explain = &clistyle.Terminal{}
	}
	body, failure := priceCore(t, root, span.Now, readable).usageReport(t.Context(), span, form)
	if failure != nil {
		t.Fatal(failure)
	}
	return string(body)
}

func datedRow(start *string) pricing.Row {
	return pricing.Row{Model: "gemini-dated", EffectiveFrom: start, Source: "https://example.test/gemini-dated",
		AsOf: "2026-11-27", TableVersion: "2099-01-01"}
}

type explainedReport struct {
	Explanation []priceExplanation `json:"priceExplanation"`
	Usage       struct {
		Models []usageModelReport `json:"models"`
	} `json:"usage"`
}

func readExplained(t *testing.T, body string) explainedReport {
	t.Helper()
	var report explainedReport
	if err := json.Unmarshal([]byte(body), &report); err != nil {
		t.Fatal(err)
	}
	return report
}

func TestExplainPriceNamesTheRowThatPricedEachModel(t *testing.T) {
	root := priceFixtureRoot(t)
	dated := "2026-12-01"
	nocache := pricing.Row{Model: "gemini-nocache", Source: "https://example.test/gemini-nocache", AsOf: "2026-11-27", TableVersion: "2099-01-01"}
	for _, test := range []struct {
		name  string
		at    time.Time
		start *string
		cost  uint64
	}{
		{"before the date", time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC), nil, 86_400},
		{"after the date", time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC), &dated, 345_600},
	} {
		t.Run(test.name, func(t *testing.T) {
			plain := priceReport(t, root, test.at, true, "--json")
			explained := priceReport(t, root, test.at, true, "--json", "--explain-price")
			// The flag only appends one member to the unchanged document.
			prefix := strings.TrimSuffix(plain, "}\n") + `,"priceExplanation":`
			if strings.Contains(plain, "priceExplanation") || !strings.HasPrefix(explained, prefix) {
				t.Fatalf("the flag changed the report:\n%s\n%s", plain, explained)
			}
			report := readExplained(t, explained)
			want := []priceExplanation{
				{"gemini-dated", []pricing.Row{datedRow(test.start)}, []pricing.Reason{}},
				{"gemini-nocache", []pricing.Row{nocache}, []pricing.Reason{pricing.ClassPriceMissing}},
				{"gemini-unknown", []pricing.Row{}, []pricing.Reason{pricing.NoPrice}},
			}
			if !reflect.DeepEqual(report.Explanation, want) {
				t.Fatalf("explanation = %+v, want %+v", report.Explanation, want)
			}
			models := report.Usage.Models
			if len(models) != 3 || models[0].Cost == nil || models[0].Cost.Micros != test.cost {
				t.Fatalf("dated model was not priced by the named row: %+v", models)
			}
			if models[2].Cost != nil || !slices.Equal(models[2].Unavailable, []string{"no_price"}) {
				t.Fatalf("unknown model = %+v", models[2])
			}
		})
	}
}

func TestExplainPriceListsEveryRowSpendPricedWith(t *testing.T) {
	root := priceFixtureRoot(t)
	// Usage is priced now, after the date; the 24-hour spend pace reaches before it.
	report := readExplained(t, priceReport(t, root, time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), true,
		"--from", "2026-12-01T02:00:00Z", "--json", "--explain-price"))
	dated := "2026-12-01"
	want := []pricing.Row{datedRow(nil), datedRow(&dated)}
	if len(report.Explanation) != 3 || !reflect.DeepEqual(report.Explanation[0].Rows, want) {
		t.Fatalf("explanation = %+v, want dated rows %+v", report.Explanation, want)
	}
}

func TestExplainPriceText(t *testing.T) {
	root := priceFixtureRoot(t)
	at := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	var lines [][]string
	for line := range strings.Lines(priceReport(t, root, at, true, "--explain-price")) {
		lines = append(lines, strings.Fields(line))
	}
	want := [][]string{
		strings.Fields("Price table 2099-01-01 (cached)"),
		strings.Fields("gemini-dated effectiveFrom 2026-12-01 asOf 2026-11-27 table 2099-01-01 https://example.test/gemini-dated"),
		{"gemini-nocache", "class_price_missing"},
		strings.Fields("gemini-nocache effectiveFrom none asOf 2026-11-27 table 2099-01-01 https://example.test/gemini-nocache"),
		{"gemini-unknown", "no_price"},
	}
	if !reflect.DeepEqual(lines, want) {
		t.Fatalf("text = %q, want %q", lines, want)
	}
	unread := priceReport(t, root, at, false, "--explain-price")
	if !strings.Contains(unread, "No model usage was read.\n") || !strings.Contains(unread, "Incomplete: Busy (STORAGE_BUSY)\n") {
		t.Fatalf("unread usage looked complete: %q", unread)
	}
}
