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
