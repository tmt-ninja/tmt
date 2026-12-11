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
