//go:build nativecompat

package digestcmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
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

func TestDigestExplainPriceExecutable(t *testing.T) {
	binary := digestExecutable(t)
	root := usageExecutableFixture(t)
	data, err := os.ReadFile("../../../extensions/tmt-digest/contracts/vectors/usage-report-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	type history struct {
		Identities []json.RawMessage `json:"identities"`
	}
	var vectors struct {
		Cases []struct {
			Labels []UsageLabel `json:"labels"`
			Totals history      `json:"totals"`
			Series history      `json:"series"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	// One seat used a listed model and the other a model with no price row.
	vector := vectors.Cases[1]
	for name, value := range map[string]any{
		"roster": map[string]any{"identities": []UsageLabel{vector.Labels[0], vector.Labels[4]}},
		"totals": history{[]json.RawMessage{vector.Totals.Identities[0], vector.Totals.Identities[4]}},
		"series": history{[]json.RawMessage{vector.Series.Identities[0], vector.Series.Identities[4]}},
	} {
		if err := os.WriteFile(filepath.Join(root, name), mustFixtureJSON(t, value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{"HOME=" + root, "TMT_HOME=" + filepath.Join(root, "native"), "TMT_GO_HOME=" + filepath.Join(root, "go"),
		"TMT_EXECUTABLE=" + filepath.Join(root, "core"), "TMT_DIGEST_PRICING_URL=off", "NO_COLOR=1", "LC_ALL=C"}
	run := func(args ...string) string {
		t.Helper()
		got := runDigestExecutable(t, root, env, binary, append([]string{"usage", "report"}, args...)...)
		if got.code != 0 || got.stderr != "" {
			t.Fatalf("%q = %+v", args, got)
		}
		return got.stdout
	}
	const explanation = `"priceExplanation":[{"modelId":"claude-opus-5-5","rows":[{"effectiveFrom":null,"source":"https://platform.claude.com/docs/en/about-claude/pricing","asOf":"2026-11-27","pricingVersion":"2026-12-18"}],"costUnavailable":[]},` +
		`{"modelId":"future-model","rows":[],"costUnavailable":["no_price"]}],`
	clock := regexp.MustCompile(`"observedAtMs":\d+`)
	plain, explained := run("--json"), run("--json", "--explain-price")
	if !strings.Contains(explained, explanation) {
		t.Fatalf("explained report = %s", explained)
	}
	if got := strings.Replace(explained, explanation, "", 1); clock.ReplaceAllString(got, "") != clock.ReplaceAllString(plain, "") {
		t.Fatalf("the flag changed more than its own field:\n%s\n%s", got, plain)
	}
	want := "PRICES USED 2\n" +
		"  claude-opus-5-5  no start date  as of 2026-11-27  table 2026-12-18  https://platform.claude.com/docs/en/about-claude/pricing\n" +
		"  future-model     no_price                         table 2026-12-18\n"
	if got := run("--explain-price"); got != want {
		t.Fatalf("text = %q, want %q", got, want)
	}
}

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
	// The released fixture predates coverage: check it, then compare the rest.
	// The seeded history starts inside the asked window, so it is partial.
	total, ok := rows[1]["total"].(map[string]any)
	if !ok {
		t.Fatalf("report total missing: %+v", rows[1])
	}
	for _, holder := range []map[string]any{rows[0], total} {
		coverage, ok := holder["coverage"].(map[string]any)
		if !ok || coverage["complete"] != false || coverage["startsAtMs"] == nil {
			t.Fatalf("coverage = %+v", holder["coverage"])
		}
		delete(holder, "coverage")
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
