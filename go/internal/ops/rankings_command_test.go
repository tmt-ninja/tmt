package ops

import (
	"os"
	"strings"
	"testing"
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
 *consumption.history*'"windowsMs":[3600000]'*'"throughMs"'*) echo '{"identities":[{"id":"`+sceneMember+`","found":false},{"id":"other","found":false}]}' ;;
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
