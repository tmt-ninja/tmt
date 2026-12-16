package ops

import (
	"os"
	"testing"
)

func historyFixture(t *testing.T) any {
	t.Helper()
	data, err := os.ReadFile("../../../contracts/consumption-history-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	value, err := Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func fixtureSeeds(t *testing.T, fixture any) map[string]*historySeed {
	t.Helper()
	response := Path(fixture, "response")
	rows, _ := Arr(Path(response, "identities"))
	seed, ok := readHistorySeed(response, rows[0], 15_000)
	if !ok {
		t.Fatal("the contract fixture is a valid seed")
	}
	return map[string]*historySeed{"a": seed}
}

func historicalInput(fixture any, live bool) rateInput {
	resume := Path(fixture, "nextLive")
	if !live {
		rows, _ := Arr(Path(fixture, "response", "identities"))
		resume = Path(rows[0], "latest")
	}
	return rateInput{room: "redacted-room", names: map[string]string{"a": "worker"}, resumes: map[string]any{"a": resume}}
}

func TestClosedSeedAndOpenLiveDeltaNeverRecountCumulativeTokens(t *testing.T) {
	fixture := historyFixture(t)
	seeds, input := fixtureSeeds(t, fixture), historicalInput(fixture, true)
	rate := newBoardRate(3_600_000)
	tokens := func(id string, now uint64) uint64 {
		t.Helper()
		reading, _, ok := rate.observation(id, now, 60_000)
		if !ok {
			t.Fatalf("no reading at %d", now)
		}
		return reading.tokens
	}
	rate.seed(input, seeds, 22_500)
	if got := tokens("a", 22_500); got != 21 {
		t.Fatalf("seeded = %d, want 21", got)
	}
	rate.sample(input, 22_500)
	if got := tokens("a", 22_500); got != 30 {
		t.Fatalf("sampled = %d, want 30", got)
	}
	rate.sample(input, 25_000)
	if sum, ok := rate.reading(25_000, 60_000); !ok || sum.tokens != 30 {
		t.Fatalf("sum = %+v", sum)
	}
	rate.failed(26_000, 5_000)
	rate.seed(input, seeds, 27_500)
	rate.sample(input, 27_500)
	if sum, ok := rate.reading(27_500, 60_000); !ok || sum.tokens != 30 {
		t.Fatalf("reentry sum = %+v", sum)
	}
	if hour, ok := rate.reading(27_500, 3_600_000); !ok || !hour.partial {
		t.Fatalf("hour = %+v", hour)
	}
}

func TestRateTrendSlidingSlotEdges(t *testing.T) {
	// At slot 20 the three bars cover 9–12, 13–16 and 17–20.
	slot := func(n uint64) *uint64 { return &n }
	members := []*rateMember{
		{buckets: []rateBucket{
			{}, {slot: slot(8), tokens: 100}, {slot: slot(9), evidence: true},
			{slot: slot(13), tokens: 4, history: true, sourceFrom: slot(12 * rateSlotMS)},
			{slot: slot(17), tokens: 7}, {slot: slot(21), tokens: 100},
		}},
		{buckets: []rateBucket{{slot: slot(20), tokens: 2}, {slot: slot(17), tokens: 1}}},
	}
	check := func(now uint64, whole bool, want ...int) {
		t.Helper()
		got := rateTrend(members, now*rateSlotMS, 60_000, len(want), whole)
		for i, n := range want {
			actual := -1.0
			if got[i] != nil {
				actual = *got[i]
			}
			if actual != float64(n) {
				t.Fatalf("slot %d whole=%v bar %d: got %v want %d (-1 unknown)", now, whole, i, actual, n)
			}
		}
	}
	check(20, true, 0, -1, 10)
	check(20, false, 0, 4, 10)
	check(21, true, 4, 8, 102)
}

func TestProviderTokensSingleDriverAllocations(t *testing.T) {
	bucket := rateBucket{provider: providerDriver(3), tokens: 27}
	var got uint64
	allocs := testing.AllocsPerRun(100, func() {
		got = 0
		for driver, tokens := range providerTokensIn(bucket, nil) {
			if driver == 3 {
				got += tokens
			}
		}
	})
	if got != 27 || allocs != 0 {
		t.Fatalf("single driver delivered %d tokens with %.0f allocations", got, allocs)
	}
}

func TestMeterProjectionFreshness(t *testing.T) {
	r := newBoardRate(60_000)
	m := &boardMeter{rate: r}
	member := r.member("worker")
	member.began, member.reporter = ptr(uint64(0)), true
	record := func(now, tokens uint64) {
		member.interval(member.sampled, now, true, false, tokens, providerDriver(0), r.slots)
	}
	record(60_000, 3)
	first := m.memberTrendWindow("worker", 60_000, 60_000, 12)
	record(60_100, 0)
	if same := m.memberTrendWindow("worker", 60_100, 60_000, 12); &same[0] != &first[0] {
		t.Fatal("unchanged sample discarded the trend")
	}
	record(60_200, 4)
	changed := m.memberTrendWindow("worker", 60_200, 60_000, 12)
	if changed[11] == nil || *changed[11] != 7 || *first[11] != 3 {
		t.Fatal("same-slot increase was stale or rewrote the prior projection")
	}
	next := m.memberTrendWindow("worker", 65_000, 60_000, 12)
	if next[10] == nil || *next[10] != 7 || next[11] != nil {
		t.Fatal("five-second slot did not advance")
	}
	history := &rateMember{began: ptr(uint64(0)), buckets: []rateBucket{{
		slot: ptr(uint64(2)), history: true, evidence: true, tokens: 8, sourceFrom: ptr(uint64(5000)),
	}}}
	at, _, _ := history.reading(65_000, 60_000)
	after, _, _ := history.reading(65_001, 60_000)
	if at.tokens != 8 || after.tokens != 0 {
		t.Fatal("history stayed visible past the rolling cutoff inside the slot")
	}
}
