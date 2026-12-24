package ops

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRankingsCommand(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	path, _ := viewFixture(t, "[board]\nlive_window='1d'\n")
	var buckets []any
	for start := orchWed23 - orchDay; start < orchWed23; start += rollupResolution {
		buckets = append(buckets, Obj("fromMs", Num(start), "toMs", Num(start+rollupResolution), "coveredMs", Num(rollupResolution),
			"inputTokens", Num(1), "cachedInputTokens", Num(0), "outputTokens", Num(0), "complete", true, "gap", false, "discontinuous", false))
	}
	series := Obj("fromMs", Num(orchWed23-orchDay), "toMs", Num(orchWed23), "bucketMs", Num(rollupResolution), "windowMs", Num(orchDay), "buckets", buckets)
	history := Obj("throughMs", Num(orchWed23), "asOfMs", Num(orchWed23), "identities", []any{
		Obj("id", sceneMember, "found", true, "availableFromMs", Num(orchWed23-orchDay), "windows", []any{series}), Obj("id", "other", "found", false)})
	core := fakeTMT(t, `[ "$*" = "api --session" ] || exit 1
while read -r request; do
 case "$request" in
 *board.config*) echo '{"paths":{"global":"`+path+`"}}' ;;
 *board.members*) echo '{"identities":[{"id":"`+sceneMember+`","name":"worker"},{"id":"other","name":"missing"},{"id":"retired","name":"gone","retired":true}]}' ;;
 *consumption.limits*) echo '{"observedAtMs":1,"accounts":[]}' ;;
 *consumption.history*'"windowsMs":[86400000]'*) echo '`+Encode(history)+`' ;;
 *consumption.history*'"windowsMs":[55000]'*'"throughMs"'*) echo '{"identities":[{"id":"`+sceneMember+`","found":false},{"id":"other","found":false}]}' ;;
 *) exit 1 ;;
 esac
done`)
	t.Setenv("TMT_EXECUTABLE", core.executable)
	status, out, stderr := run(t, "squad", "rankings", "--json")
	doc, err := Decode([]byte(out))
	if status != 0 || err != nil || Path(doc, "window") != "1d" || Path(doc, "coverage", "expected") != Num(2) || Path(doc, "coverage", "reporting") != Num(1) || Path(doc, "coverage", "partial") != true {
		t.Fatalf("bad coverage %v %s %s", status, out, stderr)
	}
	for _, key := range []string{"agents", "providers"} {
		rows, _ := Arr(Path(doc, key))
		if len(rows) != 1 || Path(rows[0], "tokens") != Num(288) {
			t.Fatalf("wrong %s: %s", key, out)
		}
	}
	if status, out, stderr := run(t, "squad", "rankings"); status != 0 || !strings.Contains(out, "1d · 1/2 reporting · partial") || !strings.Contains(out, "1. worker  288") {
		t.Fatal(out, stderr)
	}
	if err := os.WriteFile(path, []byte("[board]\nlive_window='60s'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if status, out, stderr := run(t, "squad", "rankings"); status != 0 || !strings.Contains(out, "60s · 0/2 reporting · partial") || !strings.Contains(out, "Agents · tokens\n—") {
		t.Fatal(out, stderr)
	}
	if entries, err := os.ReadDir(cache); err != nil || len(entries) > 0 {
		t.Fatalf("rankings wrote cache: %v %v", entries, err)
	}
	if status, _, _ := run(t, "squad", "rankings", "--edit"); status != usageExit {
		t.Fatal("unexpected flag accepted")
	}
}

// One total a member ranks as all slots do. Only a member with tokens that no
// driver is recorded for is read slot by slot.
func TestRankingTotalsRankAsAllSlotsDo(t *testing.T) {
	const cut = uint64(9_000_000)
	split := func(driver string, tokens uint64) any {
		return []any{Obj("driver", driver, "inputTokens", Num(tokens), "outputTokens", Num(0), "cachedInputTokens", Num(0))}
	}
	latest := Obj("driver", "codex", "session", "s", "consumption", Obj("inputTokens", Num(9000), "outputTokens", Num(0), "cachedInputTokens", Num(0),
		"epoch", "11111111-1111-4111-8111-111111111111", "sequence", Num(9), "observedAtMs", Num(cut-1000), "complete", true, "gap", false))
	// The answer of Core: each slot has one token, "both" changes its driver
	// half an hour ago and "older" has slots without a driver.
	asked := map[uint64][]string{}
	read := func(_ string, q any, _ time.Duration) (any, *SquadError) {
		ids, _ := Arr(Path(q, "identityIds"))
		windows, _ := Arr(Path(q, "windowsMs"))
		window, _ := U64(windows[0])
		maximum, _ := U64(Path(q, "maxBuckets"))
		width := ceilDiv(window/rateSlotMS, maximum) * rateSlotMS
		var rows []any
		for _, value := range ids {
			id, _ := Str(value)
			asked[maximum] = append(asked[maximum], id)
			var buckets []any
			for from := cut - window; from < cut; from += width {
				count := map[string]uint64{}
				for slot := from; slot < min(from+width, cut); slot += rateSlotMS {
					switch {
					case id == "idle":
					case id == "older" && slot < cut-600_000 && slot%10_000 == 0:
						count[""]++
					case id == "both" && slot < cut-1_800_000:
						count["claude"]++
					default:
						count["codex"]++
					}
				}
				drivers := []any{}
				for _, driver := range []string{"claude", "codex"} {
					if count[driver] > 0 {
						part, _ := Arr(split(driver, count[driver]))
						drivers = append(drivers, part...)
					}
				}
				bucket := Obj("fromMs", Num(from), "toMs", Num(min(from+width, cut)), "coveredMs", Num(min(from+width, cut)-from),
					"inputTokens", Num(count[""]+count["claude"]+count["codex"]), "outputTokens", Num(0), "cachedInputTokens", Num(0),
					"complete", true, "gap", false, "discontinuous", false)
				if len(drivers) > 0 {
					bucket.Set("byDriver", drivers)
				}
				buckets = append(buckets, bucket)
			}
			rows = append(rows, Obj("id", id, "found", true, "reporting", true, "availableFromMs", Num(cut-7_000_000), "lastSampleAtMs", Num(cut-1000), "latest", latest,
				"windows", []any{Obj("windowMs", Num(window), "fromMs", Num(cut-window), "toMs", Num(cut), "bucketMs", Num(width), "buckets", buckets)}))
		}
		return Obj("asOfMs", Num(cut+1000), "throughMs", Num(cut), "retainedFromMs", Num(cut-7_200_000), "resolutionMs", Num(rateSlotMS), "identities", rows), nil
	}
	ids := []string{"both", "idle", "older", "plain"}
	for _, window := range []ActivityWindow{ActivityMinute, ActivityHour} {
		ranked := func(read func() (map[string]*historySeed, bool)) string {
			members := map[string]*OpsMember{}
			input := rateInput{names: map[string]string{}, resumes: map[string]any{}}
			for _, id := range ids {
				members[id], input.resumes[id] = &OpsMember{ID: id, Name: id}, Obj("driver", "codex")
			}
			snapshot := OpsWorkspaceSnapshot{Roster: OpsRoster{Members: members}, Preferences: OpsPreferences{LiveWindow: window}}
			a := &boardApp{view: &boardView{home: &boardHome{workspace: snapshot}}}
			seeds, ok := read()
			if !ok {
				t.Fatal("history not admitted")
			}
			a.history.meter = newBoardMeter(TokenRate{}, input, cut+1000)
			a.history.meter.seed(input, seeds, cut+1000, true)
			return Encode(a.rankingsDocument(a.liveUsageAt(cut + 1000)))
		}
		clear(asked)
		want := ranked(func() (map[string]*historySeed, bool) { return readLiveHistory(ids, cut, read) })
		clear(asked)
		got := ranked(func() (map[string]*historySeed, bool) { return readWindowTotals(ids, cut, window.tokenWindow(), read) })
		if got != want || !strings.Contains(got, `"tokens":`) {
			t.Fatalf("%d\n got %s\nwant %s", window, got, want)
		}
		if len(asked[1]) != len(ids) || window == ActivityHour && !slices.Equal(asked[720], []string{"older"}) || window == ActivityMinute && len(asked[720]) != 0 {
			t.Fatalf("reads = %v", asked)
		}
	}
}

func TestRankingsPanelOrder(t *testing.T) {
	a := liveScene(t, "live-activity", boardLooks()[0].look)
	u := a.liveUsageAt(a.nowMS)
	doc := a.rankingsDocument(u)
	providers, _ := Arr(doc.Get("providers"))
	agents, _ := Arr(doc.Get("agents"))
	if len(providers) != len(u.providers) || len(providers) < 2 || len(agents) != len(u.leaders) || len(agents) == 0 {
		t.Fatal(Encode(doc))
	}
	for i, p := range u.providers {
		var expected any = Num(p.tokens)
		if u.partial && p.tokens == 0 {
			expected = nil
		}
		if Path(providers[i], "name") != p.label() || Path(providers[i], "tokens") != expected {
			t.Fatal(Encode(doc))
		}
	}
	for i, id := range u.leaders {
		if Path(agents[i], "id") != id || Path(agents[i], "tokens") != Num(u.rows[id].tokens) {
			t.Fatal(Encode(doc))
		}
	}
}

func TestRankingsPartialCoverage(t *testing.T) {
	a := liveScene(t, "live-activity", boardLooks()[0].look)
	provider := &liveProvider{id: "claude"}
	u := liveUsage{rows: map[string]rateReading{sceneMember: {}}, providers: []*liveProvider{provider}, partial: true, expected: 2}
	check := func(label string, tokens any) {
		t.Helper()
		rows, _ := Arr(a.rankingsDocument(u).Get("providers"))
		if got := u.providerAmount(provider); got != label || len(rows) != 1 || !rows[0].(*Object).Has("tokens") || Path(rows[0], "tokens") != tokens {
			t.Fatal(got, Encode(rows))
		}
	}
	check("—", nil)
	provider.tokens = 10
	check("~10", Num(10))
	provider.tokens = 0
	u.partial = false
	u.expected = 1
	check("0", Num(0))
}
