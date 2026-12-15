package ops

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The board's read lane samples Core's consumption.limits and the listing's
// own rateLimits, and the Providers panel shows them (#7763).
func TestReloadSamplesProviderLimitsIntoTheProvidersPanel(t *testing.T) {
	const hour = uint64(3_600_000)
	base := nowMS() / 1000 * 1000
	observed := base - 60_000
	claudeReset, codexReset := observed+87*hour, observed+100*hour
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	// Three hours ago the Claude account had 60% left of the same week.
	samples := filepath.Join(cache, "tmt-ops", "limits", limitsFile)
	if err := os.MkdirAll(filepath.Dir(samples), 0o700); err != nil {
		t.Fatal(err)
	}
	seeded := fmt.Sprintf(`{"version":1,"providers":{"claude.0123456789ab":[[%d,60.0,%d,null,null]]},"accounts":{"claude.0123456789ab":"work"}}`, observed-3*hour, claudeReset)
	if err := os.WriteFile(samples, []byte(seeded), 0o600); err != nil {
		t.Fatal(err)
	}
	account := `{"key":"0123456789ab","label":"work"}`
	limits := fmt.Sprintf(`{"observedAtMs":%d,"accounts":[{"driver":"claude","account":%s,"rateLimits":{"provider":"claude","observedAtMs":%d,"windows":[{"windowMinutes":300,"usedPercent":27.0,"resetsAtMs":%d},{"windowMinutes":10080,"usedPercent":58.0,"resetsAtMs":%d}],"account":%s}}]}`,
		base, account, observed, observed+2*hour, claudeReset, account)
	codex := fmt.Sprintf(`"resume":{"driver":"codex","consumption":{"rateLimits":{"provider":"codex","observedAtMs":%d,"windows":[{"windowMinutes":300,"usedPercent":12.0,"resetsAtMs":%d},{"windowMinutes":10080,"usedPercent":90.0,"resetsAtMs":%d}]}}}`,
		observed, observed+2*hour, codexReset)
	room := `{"id":"` + sceneRoom + `","name":"squad-product","revision":2,"retired":false,"memberIds":["` + sceneMember + `"]}`
	identity := `{"id":"` + sceneMember + `","name":"worker","lifetime":"saved","presence":"active","state":"working",` + codex + `}`
	core := fakeTMT(t, `case "$1" in
room) printf '%s\n' '{"rooms":[`+room+`]}' ;;
config) printf '%s\n' '{"paths":{"global":"`+filepath.Join(t.TempDir(), "config.toml")+`"}}' ;;
ls) printf '%s\n' '{"identities":[`+identity+`]}' ;;
api) input=$(cat)
  case "$input" in
  *rooms.roster*) printf '%s\n' '{"room":`+room+`,"members":[{"id":"`+sceneMember+`","name":"worker","lifetime":"saved","status":null,"metadata":{}}]}' ;;
  *user.identity*) printf '%s\n' '{"identityId":"33333333-3333-4333-8333-333333333333","name":"Owner"}' ;;
  *consumption.limits*) printf '%s\n' '`+limits+`' ;;
  *board.config*) printf '%s\n' '{"paths":{"global":"`+filepath.Join(t.TempDir(), "config.toml")+`"}}' ;;
  *board.members*) printf '%s\n' '{"identities":[`+identity+`]}' ;;
  *) printf '%s\n' '{}' ;;
  esac ;;
*) exit 9 ;;
esac`)
	board, err := OpenBoard(core, BoardOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if board.app.limits != nil {
		t.Fatal("no standings before the first read")
	}
	job, _ := board.Reload()
	board.Apply(job.Run(core))
	if board.app.err != nil {
		t.Fatalf("load failed: %s", *board.app.err)
	}
	held := board.app.limits
	if len(held) != 2 || held[0].provider.driver != "claude" || held[1].provider.driver != "codex" {
		t.Fatalf("standings = %+v", held)
	}

	// The same standings on the Providers panel, painted at the sample's clock.
	a := liveScene(t, "live-providers", boardLooks()[0].look)
	a.limits, a.nowMS = held, base
	b := tui.EmptyBuffer(tui.NewRect(0, 0, 240, 36))
	a.renderFrame(b)
	lines, _ := encodeFrame(b)
	clock := func(at uint64) string { return a.providerClock(at) }
	want := map[string][]string{
		// 5h 73% left, 7d 42% left; 6%/h for three hours empties it in 7 h.
		"Claude": {"73%", "42%", "Out " + clock(base+7*hour), clock(claudeReset)},
		// The listing's own Codex windows, with no history to project.
		"Codex": {"88%", "10%", "—", clock(codexReset)},
	}
	header := ""
	for _, line := range lines {
		if strings.Contains(line, "FORECAST") {
			header = line
		}
	}
	if !strings.Contains(header, "RESET") {
		t.Fatalf("no RESET column in %q", header)
	}
	for name, cells := range want {
		row := ""
		for _, line := range lines {
			if strings.Contains(line, name) && strings.Contains(line, cells[0]) {
				row = line
			}
		}
		at := strings.Index(row, cells[0])
		for _, cell := range cells {
			next := strings.Index(row[max(at, 0):], cell)
			if row == "" || next < 0 {
				t.Fatalf("%s: missing %q in %q", name, cell, row)
			}
			at += next + len(cell)
		}
	}

	// The cache now holds the account's new reading beside the seeded one.
	saved, readErr := os.ReadFile(samples)
	if readErr != nil || !strings.Contains(string(saved), fmt.Sprintf("[%d,42.0,%d,73.0,%d]", observed, claudeReset, observed+2*hour)) {
		t.Fatalf("samples = %s, %v", saved, readErr)
	}
}

func TestFooterLimitsReadOnlyTheExactStatusline(t *testing.T) {
	const at = uint64(1_000_000)
	reading, ok := readFooterLimits("model x\n5h 98.0% (3h14m)  7d 61% (4d03h)\n", at)
	if !ok || reading.weekly != (limitWindow{61, at + (4*24*60+3*60)*60_000}) || *reading.short != (limitWindow{98, at + (3*60+14)*60_000}) {
		t.Fatalf("reading = %+v, %v", reading, ok)
	}
	for _, line := range []string{
		"5h 98% (3h14m)",
		"5h 98% (3h14m) 7d 61% (8d00h)",
		"5h -1% (3h) 7d 61% (4d)",
		"5h 98% (14m3h) 7d 61% (4d)",
		"5h 98% (3h) 5h 97% (3h) 7d 61% (4d)",
		"5h 98% (3h) 7d 1e1% (4d)",
	} {
		if _, ok := readFooterLimits(line, at); ok {
			t.Fatalf("%q read as limits", line)
		}
	}
}

// The Providers FORECAST also projects the last 3 h of tokens at the points
// per token the last 24 h cost, from the Activity day series (#7768).
func TestProvidersForecastProjectsRecentTokens(t *testing.T) {
	const hour = uint64(3_600_000)
	a := liveScene(t, "live-providers", boardLooks()[0].look)
	now := a.nowMS
	// 42% left, resetting in 60 h; every measured rate lasts past the reset.
	a.limits = []limitStanding{{
		provider: boardProviderNamed("codex"),
		latest:   &limitReading{observedAtMs: now - 60_000, weekly: limitWindow{42, now + 60*hour}},
		rates:    limitRates{hours3: ptr(0.4), hours6: ptr(0.4), hours24: ptr(0.5), sinceReset: ptr(0.4)},
	}}
	row := func() string {
		b := tui.EmptyBuffer(tui.NewRect(0, 0, 240, 36))
		a.renderFrame(b)
		lines, _ := encodeFrame(b)
		for _, line := range lines {
			// The panel row, not the header's limits summary.
			if strings.Contains(line, "Codex") && strings.Contains(line, "42%") && !strings.Contains(line, "OPS / UI") {
				return line
			}
		}
		t.Fatalf("no Codex row in\n%s", strings.Join(lines, "\n"))
		return ""
	}
	if got := row(); !strings.Contains(got, "Past reset") {
		t.Fatalf("without a day series: %q", got)
	}
	// The worker's day: 24 000 tokens, 6 000 in the last 3 h. At 0.5%/h for
	// the day that is 1%/h now, which empties the window in 42 h.
	day := make([]historySlice, 24)
	start := now/hour*hour - 24*hour
	for i := range day {
		day[i] = historySlice{fromMS: start + uint64(i)*hour, toMS: start + uint64(i+1)*hour, complete: true, inputTokens: 900}
		if i >= 21 {
			day[i].inputTokens = 2000
		}
	}
	day[0].inputTokens = 0
	a.activityData = activityData{window: DigestDay, rows: map[string][]historySlice{sceneMember: day}}
	if got, want := row(), "Out "+a.providerClock(now+42*hour); !strings.Contains(got, want) {
		t.Fatalf("with the day series: %q, want %q", got, want)
	}
	// One incomplete hour leaves the driver without an honest total.
	day[5].complete = false
	if got := row(); !strings.Contains(got, "Past reset") {
		t.Fatalf("with an incomplete hour: %q", got)
	}
}
