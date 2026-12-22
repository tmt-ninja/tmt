//go:build nativecompat

package digestcmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/digesthistory"
)

func TestDigestUsageExecutable(t *testing.T) {
	binary := digestExecutable(t)
	root := usageExecutableFixture(t)
	env := []string{"HOME=" + root, "TMT_HOME=" + filepath.Join(root, "native"), "TMT_GO_HOME=" + filepath.Join(root, "go"),
		"TMT_EXECUTABLE=" + filepath.Join(root, "core"), "TMT_DIGEST_PRICING_URL=off", "NO_COLOR=1", "LC_ALL=C"}
	fixtureBefore := usageFixtureBytes(t, root)
	before := time.Now().UnixMilli()
	got := runDigestExecutable(t, root, env, binary, "usage", "report", "--json")
	if got.code != 0 || got.stderr != "" {
		t.Fatalf("usage report = %+v", got)
	}
	var document map[string]any
	if err := json.Unmarshal([]byte(got.stdout), &document); err != nil {
		t.Fatal(err)
	}
	stamp, ok := document["observedAtMs"].(float64)
	if !ok || int64(stamp) < before || int64(stamp) > time.Now().UnixMilli() {
		t.Fatalf("usage report clock = %v", document["observedAtMs"])
	}
	delete(document, "observedAtMs")
	var tables [3]executableResult
	for i, mode := range []string{"usage", "credits", "exchange"} {
		tables[i] = runDigestExecutable(t, root, env, binary, "usage", "report", "--csv", mode)
		if tables[i].code != 0 || tables[i].stderr != "" {
			t.Fatalf("%s report = %+v", mode, tables[i])
		}
	}
	if after := usageFixtureBytes(t, root); !reflect.DeepEqual(fixtureBefore, after) {
		t.Fatalf("usage report changed the fixture")
	}
	assertUsageJSON(t, document, digestFixture(t, "usage"))
	want := [3]executableResult{
		{stdout: "id,name,retired,line,model,input,output,cached,coveredMs,windowMs,startsAtMs,complete,unavailable,cause\n10000000-0000-4000-8000-000000000001,claude-seat,false,unattributed,,40,4,10,7200000,86400000,1799913600000,false,,\n,other sessions,,,,,,,,,,,no_source,\n"},
		{stdout: "fromMs,toMs,balance,observedAtMs,hasCredits,unlimited,serviceTiers\n"},
		{stdout: "senderId,sender,recipientId,recipient,kind,count,bytes\n"},
	}
	if tables != want {
		t.Fatalf("CSV = %+v, want %+v", tables, want)
	}
}

func TestDigestUsageExplainPriceExecutable(t *testing.T) {
	binary := digestExecutable(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const member = "10000000-0000-4000-8000-000000000001"
	roster := mustFixtureJSON(t, map[string]any{"identities": []UsageLabel{{ID: member, Name: strPtr("worker")}}})
	dataRoot := []byte("{\"dataRoot\":" + strconv.Quote(root) + "}")
	nowMs := uint64(time.Now().UnixMilli())
	fromMs := nowMs - 86_400_000
	totals := mustFixtureJSON(t, map[string]any{
		"identities": []map[string]any{{
			"id":    member,
			"found": true,
			"windows": []map[string]any{{
				"availableFromMs": fromMs,
				"windowMs":        86_400_000,
				"fromMs":          fromMs,
				"toMs":            nowMs,
				"buckets": []map[string]any{{
					"inputTokens":       2_000_000,
					"outputTokens":      2_000_000,
					"cachedInputTokens": 0,
					"coveredMs":         86_400_000,
					"fromMs":            fromMs,
					"toMs":              nowMs,
					"complete":          true,
					"byModel": []map[string]any{
						{"modelId": "gemini-4-argon", "inputTokens": 1_000_000, "outputTokens": 1_000_000, "cachedInputTokens": 0, "cacheWriteTokens": 0},
						{"modelId": "unknown-model", "inputTokens": 1_000_000, "outputTokens": 1_000_000, "cachedInputTokens": 0, "cacheWriteTokens": 0},
					},
				}},
			}},
		}},
	})
	series := mustFixtureJSON(t, map[string]any{
		"identities": []map[string]any{{
			"id":    member,
			"found": true,
			"windows": []map[string]any{{
				"availableFromMs": fromMs,
				"windowMs":        86_400_000,
				"fromMs":          fromMs,
				"toMs":            nowMs,
				"buckets":         []map[string]any{},
			}},
		}},
	})
	flow := mustFixtureJSON(t, map[string]any{
		"sinceMs":      fromMs,
		"observedAtMs": nowMs,
		"rows":         []map[string]any{},
	})
	for name, body := range map[string][]byte{"roster": roster, "storage": dataRoot, "totals": totals, "series": series, "flow": flow} {
		if err := os.WriteFile(filepath.Join(root, name), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	script := `#!/bin/sh
case "$*" in
  'identity ls --json') /bin/cat "$HOME/roster";;
  'x flow --since 24h --bucket 24h --json') /bin/cat "$HOME/flow";;
  api)
    read -r request || :
    case "$request" in
      *'"operation":"storage.root"'*) /bin/cat "$HOME/storage";;
      *'"operation":"consumption.limits"'*) printf '%s\n' '{"accounts":[]}';;
      *'"operation":"consumption.history"'*'"maxBuckets":1'*) /bin/cat "$HOME/totals";;
      *'"operation":"consumption.history"'*'"maxBuckets":24'*) /bin/cat "$HOME/series";;
      *) exit 9;;
    esac;;
  *) exit 9;;
esac
`
	if err := os.WriteFile(filepath.Join(root, "core"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + root, "TMT_HOME=" + filepath.Join(root, "native"), "TMT_GO_HOME=" + filepath.Join(root, "go"),
		"TMT_EXECUTABLE=" + filepath.Join(root, "core"), "TMT_DIGEST_PRICING_URL=off", "NO_COLOR=1", "LC_ALL=C"}

	plain := runDigestExecutable(t, root, env, binary, "usage", "report", "--json")
	if plain.code != 0 || plain.stderr != "" || strings.Contains(plain.stdout, "priceExplanation") {
		t.Fatalf("plain json = %+v", plain)
	}
	text := runDigestExecutable(t, root, env, binary, "usage", "report", "--explain-price")
	if text.code != 0 || text.stderr != "" {
		t.Fatalf("explain-price text = %+v", text)
	}
	for _, want := range []string{
		"Pricing table version: 2026-12-18 (built-in)",
		"gemini-4-argon: modelId=gemini-4-argon effectiveFrom=2026-12-01 source=https://ai.google.dev/gemini-api/docs/pricing asOf=2026-11-27 version=2026-12-18",
		"unknown-model: missing=no_price version=2026-12-18",
	} {
		if !strings.Contains(text.stdout, want) {
			t.Fatalf("explain-price text missing %q:\n%s", want, text.stdout)
		}
	}
	explained := runDigestExecutable(t, root, env, binary, "usage", "report", "--explain-price", "--json")
	if explained.code != 0 || explained.stderr != "" {
		t.Fatalf("explain-price json = %+v", explained)
	}
	var doc struct {
		Usage struct {
			Models []struct {
				ID               string         `json:"modelId"`
				CostUnavailable  []string       `json:"costUnavailable"`
				PriceExplanation map[string]any `json:"priceExplanation"`
			} `json:"models"`
		} `json:"usage"`
	}
	if err := json.Unmarshal([]byte(explained.stdout), &doc); err != nil || len(doc.Usage.Models) != 2 {
		t.Fatalf("explain-price json decode = %v, %+v", err, doc)
	}
	argon, unknown := doc.Usage.Models[0], doc.Usage.Models[1]
	if argon.ID != "gemini-4-argon" || argon.PriceExplanation["effectiveFrom"] != "2026-12-01" ||
		argon.PriceExplanation["pricingVersion"] != "2026-12-18" || argon.PriceExplanation["source"] != "https://ai.google.dev/gemini-api/docs/pricing" ||
		argon.PriceExplanation["asOf"] != "2026-11-27" || argon.PriceExplanation["reason"] != nil {
		t.Fatalf("argon explanation = %+v", argon)
	}
	if unknown.ID != "unknown-model" || !reflect.DeepEqual(unknown.CostUnavailable, []string{"no_price"}) ||
		unknown.PriceExplanation["reason"] != "no_price" || unknown.PriceExplanation["modelId"] != nil ||
		unknown.PriceExplanation["pricingVersion"] != "2026-12-18" {
		t.Fatalf("unknown explanation = %+v", unknown)
	}
}

func strPtr(text string) *string { return &text }

func digestFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func usageExecutableFixture(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("../../../extensions/tmt-digest/contracts/vectors/usage-report-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Cases []struct {
			Labels []UsageLabel    `json:"labels"`
			Totals json.RawMessage `json:"totals"`
			Series json.RawMessage `json:"series"`
			Flow   json.RawMessage `json:"flow"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &document); err != nil || len(document.Cases) < 3 {
		t.Fatalf("cannot read frozen vector: %v", err)
	}
	vector := document.Cases[2]
	roster := mustFixtureJSON(t, map[string]any{"identities": vector.Labels})
	dataRoot := []byte("{\"dataRoot\":" + strconv.Quote(root) + "}")
	for name, body := range map[string][]byte{"roster": roster, "storage": dataRoot, "totals": vector.Totals,
		"series": vector.Series, "flow": vector.Flow} {
		if err := os.WriteFile(filepath.Join(root, name), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	script := `#!/bin/sh
case "$*" in
  'identity ls --json') /bin/cat "$HOME/roster";;
  'x flow --since 24h --bucket 24h --json') /bin/cat "$HOME/flow";;
  api)
    read -r request || :
    case "$request" in
      *'"operation":"storage.root"'*) /bin/cat "$HOME/storage";;
      *'"operation":"consumption.limits"'*) printf '%s\n' '{"accounts":[]}';;
      *'"operation":"consumption.history"'*'"maxBuckets":1'*) /bin/cat "$HOME/totals";;
      *'"operation":"consumption.history"'*'"maxBuckets":24'*) /bin/cat "$HOME/series";;
      *) exit 9;;
    esac;;
  *) exit 9;;
esac
`
	if err := os.WriteFile(filepath.Join(root, "core"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return root
}

func mustFixtureJSON(t *testing.T, value any) []byte {
	t.Helper()
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func usageFixtureBytes(t *testing.T, root string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	files := make(map[string]string, len(entries))
	for _, entry := range entries {
		body, err := os.ReadFile(filepath.Join(root, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		files[entry.Name()] = string(body)
	}
	return files
}

func TestDigestStoredDecisionsExecutable(t *testing.T) {
	const member = "10000000-0000-4000-8000-000000000001"
	binary := digestExecutable(t)
	stamp := uint64(time.Now().UnixMilli()) - 20_000
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	seedExecutableDecision(t, root, member, stamp)
	database := filepath.Join(root, "digest", "history", "history.sqlite")
	before, err := os.ReadFile(database)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "core")
	code := "#!/bin/sh\ncase \"$*\" in\n" +
		"  'identity ls --json') printf '%s\\n' '{\"identities\":[{\"id\":\"" + member + "\",\"name\":\"worker\"}]}' ;;\n" +
		"  'config show --json') printf '%s\\n' '{\"paths\":{\"global\":" + strconv.Quote(filepath.Join(root, "config.json")) + "}}' ;;\n" +
		"  api) read -r request || :; case \"$request\" in\n" +
		"    *'\"operation\":\"storage.root\"'*) printf '%s\\n' '{\"dataRoot\":" + strconv.Quote(root) + "}' ;;\n" +
		"    *'\"operation\":\"digest.wakeTurns\"'*) printf '%s\\n' '{\"turns\":[],\"more\":false}' ;;\n" +
		"    *) exit 9;; esac;;\n  *) exit 9;;\nesac\n"
	if err := os.WriteFile(path, []byte(code), 0700); err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + root, "TMT_HOME=" + filepath.Join(root, "native"), "TMT_GO_HOME=" + filepath.Join(root, "go"),
		"TMT_EXECUTABLE=" + path, "TMT_DIGEST_PRICING_URL=off", "NO_COLOR=1", "LC_ALL=C"}
	var rows []map[string]any
	for _, args := range [][]string{
		{"decisions", "--json"},
		{"decisions", "--report", "--recompute", "15m", "--flush-count", "2", "--json"},
	} {
		start := time.Now().UnixMilli()
		run := runDigestExecutable(t, root, env, binary, args...)
		if run.code != 0 || run.stderr != "" {
			t.Fatalf("%q = %+v", args, run)
		}
		var document map[string]any
		if err := json.Unmarshal([]byte(run.stdout), &document); err != nil {
			t.Fatal(err)
		}
		from, fromOK := document["fromMs"].(float64)
		through, throughOK := document["throughMs"].(float64)
		if !fromOK || !throughOK || int64(through)-int64(from) != 86_400_000 ||
			int64(through) < start || int64(through) > time.Now().UnixMilli() {
			t.Fatalf("%q: report bounds %v .. %v", args, from, through)
		}
		delete(document, "fromMs")
		delete(document, "throughMs")
		rows = append(rows, document)
	}
	decisions, ok := rows[0]["decisions"].([]any)
	if !ok || len(decisions) != 1 {
		t.Fatalf("seeded decision missing: %+v", rows[0])
	}
	members, ok := rows[1]["members"].([]any)
	if !ok || len(members) != 1 || members[0].(map[string]any)["turnsSaved"] != float64(1) {
		t.Fatalf("seeded checklist missing: %+v", rows[1])
	}
	if after, err := os.ReadFile(database); err != nil || string(before) != string(after) {
		t.Fatalf("reporting changed history: %v", err)
	}
	// The released fixture was seeded at this millisecond. Rebase its three
	// absolute timestamps onto this run's settlement and coverage boundaries.
	want := string(digestFixture(t, "decisions"))
	for _, offset := range []uint64{0, 80, 100} {
		want = strings.ReplaceAll(want, strconv.FormatUint(1797300299602+offset, 10), strconv.FormatUint(stamp+offset, 10))
	}
	var expected []json.RawMessage
	if err := json.Unmarshal([]byte(want), &expected); err != nil || len(expected) != len(rows) {
		t.Fatalf("decision fixture: %d rows, %v", len(expected), err)
	}
	for i, row := range rows {
		assertUsageJSON(t, row, expected[i])
	}
}

func seedExecutableDecision(t *testing.T, root, member string, stamp uint64) {
	t.Helper()
	ctx := t.Context()
	store, err := digesthistory.Open(ctx, root, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Baseline(ctx, member, stamp, 10, 2); err != nil {
		t.Fatal(err)
	}
	settled, count := stamp+50, uint64(2)
	idle, working := "idle", "working"
	event := digesthistory.Settlement{
		ChecklistID: "20000000-0000-4000-8000-000000000001", SettlementSequence: 11,
		ClaimedAtMs: stamp + 25, SettledAtMs: &settled, Outcome: "delivered",
		SealedCount: &count, RetainedCount: count, MembershipComplete: true,
		Items: []digesthistory.SettlementInput{{Sequence: 1, CreatedAtMs: stamp - 1000, PhaseAtArrival: &idle},
			{Sequence: 2, CreatedAtMs: stamp, PhaseAtArrival: &working}},
	}
	if err := store.Record(ctx, member, event, stamp+100); err != nil {
		t.Fatal(err)
	}
	if err := store.Checkpoint(ctx, member, stamp+100, 11, 3); err != nil {
		t.Fatal(err)
	}
	age, interval, outcome := uint64(1050), uint64(1_800_000), "delivered"
	if err := store.RecordDecision(ctx, digesthistory.Decision{AtMs: stamp + 80, Identity: member,
		IntervalMs: &interval, FlushCount: 5, Rule: "interval_deadline", HeldCount: 2, OldestHeldAgeMs: &age, Outcome: &outcome}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
}
