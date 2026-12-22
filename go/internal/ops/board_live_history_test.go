package ops

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Run the same API session and Digest command as the read lane. The view
// changes before the results return, without a new Core cursor.
func TestActivityReadResultsSurviveTabSwitch(t *testing.T) {
	a := liveScene(t, "live-providers", boardLooks()[0].look)
	a.snapshot().Preferences.LiveWindow, _ = parseLiveWindow("1d")
	a.syncChartRange()
	a.orch = newOrchState(orchWed23)
	s := a.snapshot()
	other := orchRosterID(2)
	s.Roster.Members[other] = &OpsMember{ID: other, Name: "core-1", State: ptr("QA"), Activity: ObservedActivity{Phase: PhaseIdle}}
	s.Roster.Squads[0].Members = append(s.Roster.Squads[0].Members, other)
	a.digestViewed(a.view)
	var buckets, saved []any
	for start := orchWed23 - orchDay; start < orchWed23; start += rollupResolution {
		buckets = append(buckets, Obj("fromMs", Num(start), "toMs", Num(start+rollupResolution), "coveredMs", Num(rollupResolution),
			"inputTokens", Num(1), "cachedInputTokens", Num(0), "outputTokens", Num(0),
			"complete", true, "gap", false, "discontinuous", false))
	}
	for start := orchWed23 - orchDay; start < orchWed23; start += orchHour {
		amount := 750
		if start+orchHour == orchWed23 {
			amount += 200
		}
		saved = append(saved, Obj("fromMs", Num(start), "toMs", Num(start+orchHour), "estimatedInputTokensAvoided", Num(amount), "complete", true, "gap", nil))
	}
	series := Obj("fromMs", Num(orchWed23-orchDay), "toMs", Num(orchWed23), "bucketMs", Num(rollupResolution), "windowMs", Num(orchDay), "buckets", buckets)
	history := Obj("throughMs", Num(orchWed23), "asOfMs", Num(orchWed23), "identities", []any{
		Obj("id", sceneMember, "found", true, "availableFromMs", Num(orchWed23-orchDay), "windows", []any{series}),
		Obj("id", other, "found", true, "availableFromMs", Num(orchWed23-orchDay), "windows", []any{series}),
	})
	digest := digestRowsDocument(t, a, true)
	members, _ := Arr(digest.Get("members"))
	for _, row := range members {
		row.(*Object).Set("heldCount", Num(3))
		savings := Path(row, "savings").(*Object)
		savings.Set("fromMs", Num(orchWed23-orchDay))
		savings.Set("throughMs", Num(orchWed23))
		savings.Set("series", saved)
	}
	api := orchRosterAPI(t)
	reply := func(view string) string {
		doc, _ := api("orchestration.read", Obj("view", view))
		return strings.ReplaceAll(Encode(doc), orchRosterID(1), sceneMember)
	}
	core := fakeTMT(t, `case "$*" in
"digest status --json") echo '`+Encode(digest)+`' ;;
"api --session")
while read -r request; do
 case "$request" in
 *consumption.history*'"windowsMs":[86400000]'*'"maxBuckets":288'*) echo '`+Encode(history)+`' ;;
 *capabilities*) echo '{"operations":["orchestration.read"]}' ;;
 *'"view":"overview"'*) echo '`+reply("overview")+`' ;;
 *'"view":"routes"'*) echo '`+reply("routes")+`' ;;
 *'"view":"talks"'*) echo '`+reply("talks")+`' ;;
 *'"view":"jobs"'*) echo '`+reply("jobs")+`' ;;
 *) echo '{"error":{"code":"UNAVAILABLE","message":"not in fixture"}}' ;;
 esac
done ;;
*) exit 9 ;;
esac`).BoardReader()
	t.Cleanup(func() {
		if err := core.CloseReader(); err != nil {
			t.Error(err)
		}
	})
	board := &BoardSession{app: a}
	key := func(ch rune) { board.Input(tui.KeyInputEvent(tui.CharKey(ch), tui.KeyModNone)) }
	key('2')
	board.Draw(210, 53)
	jobs := board.ReadJobs()
	key('1')
	if a.tab != TabAgents {
		t.Fatal("did not switch to Agents")
	}
	for _, job := range jobs {
		board.Apply(job.Run(core))
	}
	key('2')
	a.dispatchCommand("Routes")
	if !bufferContains(board.Draw(210, 53), "◷ 20") {
		t.Fatal("missing measured route after returning to Activity")
	}
	a.dispatchCommand("Usage")
	lines, _ := encodeFrame(board.Draw(210, 53))
	frame := strings.Join(lines, "\n")
	for _, want := range []string{"2 reporting", "6 held", "idle · QA", "working"} {
		if !strings.Contains(frame, want) {
			t.Errorf("missing %q after returning to Activity", want)
		}
	}
	for _, width := range []uint16{210, 160} {
		lines, _ := encodeFrame(board.Draw(width, 53))
		for _, want := range [][4]string{
			{"worker", "288", "18.2k", "3"}, {"core-1", "288", "18.2k", "3"}, {"all", "576", "36.4k", "6"},
		} {
			found := false
			for _, line := range lines {
				left, _, _ := strings.Cut(line, "│")
				cols := strings.Fields(left)
				n := len(cols)
				if n >= 5 && cols[0] == want[0] && cols[n-4] == want[1] && strings.Contains(cols[n-3], "█") && cols[n-2] == want[2] && cols[n-1] == want[3] {
					found = true
				}
			}
			if !found {
				t.Errorf("width %d: missing member fields %v", width, want)
			}
		}
		if len(a.digest.cells) != 2 {
			t.Errorf("width %d: held counts not actionable", width)
		}
	}
	if !strings.Contains(frame, "Saved ") || strings.Count(frame, "36.4k") < 3 {
		t.Fatal("expected saved series, summary and aggregate")
	}
	u := a.liveUsageAt(orchWed23)
	if u.total != 576 || len(u.rows) != 2 || u.partial || len(u.providers) == 0 {
		t.Fatalf("wrong retained header: %+v", u)
	}
	if cells := a.memberActivityCells(sceneMember); len(cells) != 12 || cells[0] == nil || *cells[0] != 24 || cells[11] == nil || *cells[11] != 24 {
		t.Fatal("missing retained activity cells")
	}
	a.refreshChart(orchWed23)
	if title := chartSummary(a.chart.observed, 1440); !strings.Contains(title, "576 tok") {
		t.Fatal(title)
	}
	a.dispatchCommand("Routes")
	if !bufferContains(board.Draw(120, 28), "◷ 20") {
		t.Fatal("short split view hides all measured routes")
	}
}

func TestActivityRetryRoutesAtSameCursor(t *testing.T) {
	a := orchCase(t, boardLooks()[0].look)
	board := &BoardSession{app: a}
	a.orch.section = sectionMatrix
	board.Draw(210, 53)
	job, ok := a.orchReadJob(time.Now())
	if !ok {
		t.Fatal("missing first route read")
	}
	board.Apply(job.Run(fakeTMT(t, "exit 9")))
	board.Draw(210, 53)
	if a.orch.failure == nil {
		t.Fatal("missing failure")
	}
	if _, ok := a.orchReadJob(time.Now()); ok {
		t.Fatal("retried without input")
	}
	board.Input(tui.KeyInputEvent(tui.CharKey('r'), tui.KeyModNone))
	if _, ok := a.orchReadJob(time.Now()); !ok {
		t.Fatal("r did not retry the failed route read")
	}
}

func TestActivityPartialObservations(t *testing.T) {
	a := liveScene(t, "live-activity", boardLooks()[0].look)
	a.snapshot().Preferences.LiveWindow, _ = parseLiveWindow("1d")
	a.syncChartRange()
	s := a.snapshot()
	s.Roster.Members["other"] = &OpsMember{ID: "other", Name: "other"}
	s.Roster.Squads[0].Members = append(s.Roster.Squads[0].Members, "other")
	doc := valuedDocument(t)
	members, _ := Arr(doc.Get("members"))
	members[0].(*Object).Set("heldCount", Num(3))
	a.labels = labelsFromDocument("digest", doc, false)
	a.activityData.rows = map[string][]historySlice{
		sceneMember: {{inputTokens: 15, complete: true}, {inputTokens: 9}},
		"other":     {{coveredMS: 1}},
	}
	a.dispatchCommand("Usage")
	board := &BoardSession{app: a}
	lines, _ := encodeFrame(board.Draw(210, 53))
	frame := strings.Join(lines, "\n")
	if strings.Count(frame, "≥24 ") != 2 || !strings.Contains(frame, "≥18.2k TOK saved") || !strings.Contains(frame, "≥3 held") {
		t.Fatal("partial totals must be lower bounds")
	}
	if n, _ := activityUsage(a.activityData.rows["other"]); n != nil || a.activityHeld(s.Roster.memberIDs()) != "" {
		t.Fatal("unknown usage or held count became a measured total")
	}
	a.digestWindow = DigestWeek
	if bufferContains(board.Draw(210, 53), "≥24 ") || a.activitySpark([]string{sceneMember}, 6) != "······" {
		t.Fatal("kept daily values after switching to the week")
	}
}

func TestActivityLiveHistory(t *testing.T) {
	const cut = 9_000_000
	ids := []string{"agent"}
	for i := range 16 {
		ids = append(ids, strconv.Itoa(i))
	}
	var buckets []any
	for i := range int(liveSlots) {
		start := uint64(cut-liveHourMS) + uint64(i)*rateSlotMS
		buckets = append(buckets, Obj("fromMs", Num(start), "toMs", Num(start+rateSlotMS), "coveredMs", Num(rateSlotMS), "complete", true, "gap", false, "discontinuous", false, "inputTokens", Num(1), "cachedInputTokens", Num(0), "outputTokens", Num(0)))
	}
	through := uint64(cut)
	pages := 0
	read := func(op string, q any, limit time.Duration) (any, *SquadError) {
		pages++
		batch, _ := Arr(Path(q, "identityIds"))
		slots, _ := U64(Path(q, "maxBuckets"))
		at, _ := U64(Path(q, "throughMs"))
		if op != "consumption.history" || len(batch) > 16 || limit <= 0 || limit > 4*time.Second || slots != 720 || at != cut {
			t.Fatal("wrong history request")
		}
		var rows []any
		for _, id := range batch {
			if id != "agent" {
				rows = append(rows, Obj("id", id, "found", false))
				continue
			}
			rows = append(rows, Obj("id", id, "found", true, "reporting", true, "availableFromMs", Num(cut-liveHourMS), "windows", []any{Obj("windowMs", Num(liveHourMS), "fromMs", Num(cut-liveHourMS), "toMs", Num(cut), "bucketMs", Num(rateSlotMS), "buckets", buckets)}))
		}
		return Obj("asOfMs", Num(cut+6000), "throughMs", Num(through), "retainedFromMs", Num(cut-7200000), "resolutionMs", Num(rateSlotMS), "identities", rows), nil
	}
	seeds, ok := readLiveHistory(ids, cut, read)
	if !ok || pages != 2 || len(seeds) != 1 || len(seeds["agent"].buckets) != 720 {
		t.Fatalf("seed admission %v pages %d", ok, pages)
	}
	r := newBoardRate(liveHourMS)
	r.seed(rateInput{resumes: map[string]any{"agent": nil}}, seeds, cut)
	for _, window := range []TokenWindow{60000, 300000, 600000, 1800000, 3600000} {
		got, ok := r.reading(cut-1, window)
		if !ok || got.tokens != uint64(window)/rateSlotMS {
			t.Fatalf("%d: %+v", window, got)
		}
	}
	through += rateSlotMS
	if _, ok := readLiveHistory(ids, cut, read); ok {
		t.Fatal("admitted a different cut")
	}
}

func TestActivityLiveHistoryRosterChange(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	home := a.view.home
	home.workspace.Preferences.LiveBoardOff = false
	home.live.input.resumes = map[string]any{"first": nil}
	a.sampleMeters(9000000)
	if _, ok := a.liveHistoryJob(); !ok {
		t.Fatal("missing initial read")
	}
	if _, ok := a.liveHistoryJob(); ok {
		t.Fatal("duplicate read")
	}
	home.live.input.resumes = map[string]any{"second": nil}
	a.sampleMeters(9005000)
	if a.history.meter.rate.members["first"] != nil || !a.history.due {
		t.Fatal("old member still visible or new read lost")
	}
}

// Usage a live sample cannot measure (an agent that starts after the board
// opened, or a new session) is read from Core once, after its slot closes, so
// an open board and a new one agree (#8709).
func TestLiveHistoryReadsUsageOfALaterSession(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	home := a.view.home
	home.workspace.Preferences.LiveBoardOff = false
	home.workspace.Preferences.LiveWindow = ActivityHour
	resume := func(session string, tokens int, sequence, observed uint64) any {
		return Obj("driver", "claude", "session", session, "consumption", Obj("inputTokens", Num(tokens), "outputTokens", Num(0), "cachedInputTokens", Num(0),
			"epoch", sceneRoom, "sequence", Num(sequence), "observedAtMs", Num(observed), "complete", true, "gap", false))
	}
	reads := 0
	// step samples at now, then answers a due read with Core's totals so far.
	step := func(now uint64, live any, counted int, latest any) {
		t.Helper()
		home.live.input.resumes = map[string]any{sceneMember: live}
		a.sampleMeters(now)
		job, due := a.liveHistoryJob()
		if !due {
			return
		}
		reads++
		through := now / rateSlotMS * rateSlotMS
		from := through - liveHourMS
		var buckets []any
		for at := from; at < through; at += rateSlotMS {
			tokens := 0
			if at == through-rateSlotMS {
				tokens = counted
			}
			buckets = append(buckets, Obj("fromMs", Num(at), "toMs", Num(at+rateSlotMS), "coveredMs", Num(0), "complete", false, "gap", true, "discontinuous", false,
				"inputTokens", Num(tokens), "cachedInputTokens", Num(0), "outputTokens", Num(0)))
		}
		var seen any
		if latest != nil {
			seen = Num(from)
		}
		answer := Obj("asOfMs", Num(now), "throughMs", Num(through), "retainedFromMs", Num(through-7_200_000), "resolutionMs", Num(rateSlotMS), "identities",
			[]any{Obj("id", sceneMember, "found", true, "reporting", latest != nil, "availableFromMs", seen, "lastSampleAtMs", seen, "latest", latest,
				"windows", []any{Obj("windowMs", Num(liveHourMS), "fromMs", Num(from), "toMs", Num(through), "bucketMs", Num(rateSlotMS), "buckets", buckets)})})
		a.Apply(job.Run(fakeTMT(t, "cat >/dev/null; cat <<'EOF'\n"+Encode(answer)+"\nEOF")))
		if a.history.reading || a.history.retryAt > now+rateSlotMS {
			t.Fatal("history answer was refused")
		}
	}
	total := func(now uint64) uint64 {
		a.nowMS = now
		return a.liveUsageAt(now).total
	}
	// panel is the usage panel on the Agents page, on either of its lists.
	panel := func(tokens string) {
		t.Helper()
		for _, agents := range []bool{false, true} {
			a.leaderboard.agents = agents
			screenOf(a, 120, 40)
			area := a.leaderboard.area
			lines := strings.Split(screenOf(a, 120, 40), "\n")
			if a.tab != TabAgents || area.IsEmpty() || !strings.Contains(strings.Join(lines[area.Y:area.Bottom()], "\n"), " "+tokens+" ") {
				t.Fatalf("agents list %t does not show %s\n%s", agents, tokens, strings.Join(lines[:10], "\n"))
			}
		}
	}
	const start = uint64(20_000_000)
	step(start, nil, 0, nil)
	if reads != 1 || total(start) != 0 {
		t.Fatalf("opening: %d reads, %d tokens", reads, total(start))
	}
	first := resume("one", 400, 1, start+6_000)
	step(start+6_100, first, 0, nil)
	if reads != 1 {
		t.Fatal("read before the slot closed")
	}
	step(start+10_000, first, 400, first)
	if reads != 2 || total(start+10_000) != 400 {
		t.Fatalf("first counter: %d reads, %d tokens, want 2 and 400", reads, total(start+10_000))
	}
	panel("~400")
	grown := resume("one", 450, 2, start+16_000)
	for at := start + 16_100; at < start+60_000; at += rateSlotMS {
		step(at, grown, 0, nil)
	}
	if reads != 2 || total(start+60_000) != 450 {
		t.Fatalf("measured growth: %d reads, %d tokens, want 2 and 450", reads, total(start+60_000))
	}
	// The new session's counter lands while an older one is still held.
	second := resume("two", 70, 1, start+61_000)
	for at := start + 61_100; at < start+120_000; at += rateSlotMS {
		step(at, second, 520, second)
	}
	if reads != 3 || total(start+120_000) != 520 {
		t.Fatalf("new session: %d reads, %d tokens, want 3 and 520", reads, total(start+120_000))
	}
	panel("~520")
}
