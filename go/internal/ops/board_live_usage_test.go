package ops

import "testing"

func TestActivityLiveUsageWindow(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	s := a.snapshot()
	s.Roster.Members = map[string]*OpsMember{"a": {ID: "a"}, "b": {ID: "b"}, "silent": {ID: "silent"}}
	r := newBoardRate(liveHourMS)
	a.history.meter = &boardMeter{rate: r}
	now := uint64(9_000_000)
	add := func(id, driver string, age, n uint64) {
		m := r.member(id)
		m.began = ptr(now - liveHourMS)
		m.buckets = append(m.buckets, rateBucket{slot: ptr((now - age) / rateSlotMS), provider: m.driver(driver), tokens: n, evidence: true})
	}
	add("a", "claude", 0, 5)
	add("a", "claude", 5000, 3)
	add("a", "agy", 60000, 20)
	add("b", "codex", 300000, 90)
	add("a", "claude", 600000, 1)
	add("a", "claude", 1800000, 7)
	add("a", "claude", 3600000, 10000)
	for _, tc := range []struct {
		window      ActivityWindow
		total, peak uint64
		count       int
		driver      string
	}{
		{ActivityMinute, 8, 8, 1, "claude"}, {ActivityFiveMinutes, 28, 28, 1, "agy"}, {ActivityTenMinutes, 118, 90, 2, "codex"}, {ActivityThirtyMinutes, 119, 90, 2, "codex"}, {ActivityHour, 126, 90, 2, "codex"},
	} {
		s.Preferences.LiveWindow = tc.window
		a.syncChartRange()
		u := a.liveUsageAt(now)
		if u.total != tc.total || u.peak != tc.peak || len(u.leaders) != tc.count || !u.partial || u.expected != 3 || u.providers[0].id != tc.driver {
			t.Fatalf("%v: %+v", tc.window, u)
		}
		var sum uint64
		for _, g := range u.providers {
			sum += g.tokens
			if g.members != 1 {
				t.Fatal("member counted twice")
			}
		}
		if sum != tc.total {
			t.Fatal("provider shares disagree with total")
		}
	}
}

func TestActivityLiveClosedTrend(t *testing.T) {
	var trend liveTrend
	for i := 5; i < 12; i++ {
		trend[i] = ptr(uint64(i))
	}
	trend[11] = ptr(uint64(3000))
	last, delta := trend.closed()
	if last == nil || *last != 27 || delta == nil || *delta != 9 {
		t.Fatal("included open cell")
	}
	trend[6] = nil
	if last, delta := trend.closed(); last == nil || delta != nil {
		t.Fatal("gap counted as zero")
	}
}

func TestLiveUsageCacheTracksReadAndTime(t *testing.T) {
	a := liveScene(t, "live-providers", boardLooks()[0].look)
	const now = uint64(3_600_000)
	r := newBoardRate(liveHourMS)
	a.history.meter = &boardMeter{rate: r}
	m := r.member(sceneMember)
	m.began, m.reporter = ptr(uint64(0)), true
	m.interval(nil, now, true, false, 12, m.driver("codex"), r.slots)
	start := a.liveUsageAt(now)
	if start.total != 12 || len(start.providers) == 0 {
		t.Fatal("no initial usage")
	}
	if a.liveUsageAt(now + 500).providers[0] != start.providers[0] {
		t.Fatal("same slot discarded unchanged usage")
	}
	m.interval(m.sampled, now+600, true, false, 8, m.driver("claude"), r.slots)
	newer := a.liveUsageAt(now + 600)
	if newer.total != 20 || len(newer.providers) != 2 || newer.providers[0].tokens != 12 || newer.providers[1].tokens != 8 {
		t.Fatalf("same-slot driver change did not reach provider totals: %+v", newer)
	}
	if u := a.liveUsageAt(now + 60_000); u.total != 0 {
		t.Fatalf("expired usage persisted: %d", u.total)
	}
}

func TestProviderSpendExpiresAtClockBoundary(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	points := make([]historySlice, 24)
	for i := range points {
		points[i] = historySlice{fromMS: uint64(i) * limitHourMS, toMS: uint64(i+1) * limitHourMS, coveredMS: limitHourMS, inputTokens: 2, complete: true}
	}
	a.snapshot().Preferences.LiveWindow, _ = parseLiveWindow("1d")
	a.syncChartRange()
	a.activityData.window = DigestDay
	seeds := map[string]*rollupSeed{sceneMember: {
		request: rollupRequest{eachMS: limitHourMS, rangeMS: 24 * limitHourMS},
		through: 24 * limitHourMS, buckets: points,
	}}
	a.holdRollups(seeds, 24*limitHourMS)
	settings := TokenRate{Enabled: true}
	a.view.homeRate = map[string]rateView{"team": {settings: settings}}
	r := newBoardRate(liveHourMS)
	a.meters = map[string]*boardMeter{"team": {settings: settings, rate: r}}
	r.member(sceneMember).observeDriver(Obj("driver", "codex"))
	a.clock.begin()
	expiry := 26 * limitHourMS
	if got := a.providerSpent(expiry - 2)["codex"]; got.day != 48 || got.last3h != 6 {
		t.Fatalf("spend = %+v", got)
	}
	a.clock.begin()
	if n := testing.AllocsPerRun(10, func() { a.providerSpent(expiry - 1) }); n != 0 || a.clock.deadline != expiry {
		t.Fatalf("reuse allocated %.0f times with deadline %d", n, a.clock.deadline)
	}
	points[5].complete = false
	a.holdRollups(seeds, 24*limitHourMS)
	if _, ok := a.providerSpent(expiry - 1)["codex"]; ok {
		t.Fatal("incomplete replacement retained previous spend")
	}
	points[5].complete = true
	a.holdRollups(seeds, 24*limitHourMS)
	if got := a.providerSpent(expiry - 1)["codex"]; got.day != 48 {
		t.Fatalf("restored spend = %+v", got)
	}
	if _, ok := a.providerSpent(expiry)["codex"]; ok {
		t.Fatal("expired series contributed spend")
	}
}
