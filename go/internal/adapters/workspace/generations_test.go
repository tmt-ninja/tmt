package workspace

import (
	"fmt"
	"reflect"
	"slices"
	"testing"
)

// The rows of native core/src/workspace/generations.rs on Go's Catalogue.append
// (native Catalogue::append) and Preferred. Go's index validation is the
// decoder's, so the read-admission row lives in TestCatalogueV1ReadBoundAndExactByteLimit.

func generationEntry(number uint64, panes, agents uint16) Generation {
	return Generation{ID: fmt.Sprintf("g:%064x", number), CapturedAtMs: number * 3_600_000, Panes: panes, Agents: agents}
}

func generationIDs(entries []Generation) []string {
	ids := make([]string, len(entries))
	for i, entry := range entries {
		ids[i] = entry.ID
	}
	return ids
}

// appendByCount judges as a team that lost half of its members would be: the
// members themselves decide in a store, see owed_test.go.
func appendByCount(history *Catalogue, entry Generation) {
	var previous Generation
	if history.Protected != nil {
		previous, _ = history.Find(*history.Protected)
	}
	history.appendJudged(entry, entry.Agents <= previous.Agents/2 && previous.Agents != 0)
}

func protectedGeneration(t *testing.T, history Catalogue) Generation {
	t.Helper()
	if history.Protected == nil {
		t.Fatal("no protected generation")
	}
	entry, found := history.Find(*history.Protected)
	if !found {
		t.Fatalf("protected generation %s is not retained", *history.Protected)
	}
	return entry
}

// repeated_shrink_cannot_age_out_the_protected_baseline
func TestGenerationsRepeatedShrinkCannotAgeOutTheProtectedBaseline(t *testing.T) {
	var history Catalogue
	good := generationEntry(1, 20, 10)
	appendByCount(&history, good)
	for number := uint64(2); number <= 100; number++ {
		appendByCount(&history, generationEntry(number, 1, 1))
		preferred, found := history.Preferred()
		latest := history.Entries[len(history.Entries)-1]
		if protectedGeneration(t, history) != good || !found || preferred != good || !latest.Shrink || len(history.Entries) > maxReadEntries {
			t.Fatalf("after %d: %+v", number, history)
		}
	}
	if history.Entries[len(history.Entries)-recentGenerations].ID != generationEntry(96, 1, 1).ID {
		t.Fatalf("retained = %v", generationIDs(history.Entries))
	}
	appendByCount(&history, generationEntry(101, 20, 10))
	latest := history.Entries[len(history.Entries)-1]
	if protectedGeneration(t, history) != latest || latest.Shrink {
		t.Fatalf("recovered history = %+v", history)
	}
}

// ordinary_decline_keeps_the_latest_non_shrink_generation_protected
func TestGenerationsOrdinaryDeclineKeepsTheLatestNonShrinkGenerationProtected(t *testing.T) {
	var history Catalogue
	for index, count := range []uint16{20, 18, 16, 14} {
		next := generationEntry(uint64(index)+1, count, count)
		appendByCount(&history, next)
		if protectedGeneration(t, history) != next || history.Entries[len(history.Entries)-1].Shrink {
			t.Fatalf("after %d panes: %+v", count, history)
		}
	}
}

// crash_after_gradual_decline_prefers_the_layout_immediately_before_it
func TestGenerationsCrashAfterGradualDeclinePrefersTheLayoutImmediatelyBeforeIt(t *testing.T) {
	var history Catalogue
	for index, count := range []uint16{20, 18, 16, 14} {
		appendByCount(&history, generationEntry(uint64(index)+1, count, count))
	}
	before := generationEntry(4, 14, 14)
	appendByCount(&history, generationEntry(5, 1, 1))
	if preferred, found := history.Preferred(); !history.Entries[len(history.Entries)-1].Shrink || !found || preferred != before {
		t.Fatalf("after the crash: %+v", history)
	}
	for number := uint64(6); number <= 100; number++ {
		appendByCount(&history, generationEntry(number, 1, 1))
		if preferred, found := history.Preferred(); protectedGeneration(t, history) != before || !found || preferred != before {
			t.Fatalf("after %d: %+v", number, history)
		}
	}
}

// #8732: five automatic snapshots within seven minutes pushed out every older
// good one, so the only copies of a full team were its last degraded minutes.
func TestGenerationsKeepTheFullestOfEachHourAndDayWhileALayoutDegrades(t *testing.T) {
	var history Catalogue
	const hour = uint64(3_600_000)
	number := uint64(0)
	add := func(at uint64, agents uint16) Generation {
		number++
		entry := generationEntry(number, 37, agents)
		entry.CapturedAtMs = at
		appendByCount(&history, entry)
		return entry
	}
	yesterday := add(1000*24*hour, 20)
	full := add(1001*24*hour, 22)
	for minute := range uint64(20) {
		add(1001*24*hour+(minute+1)*60_000, 21-uint16(minute))
	}
	for _, want := range []Generation{yesterday, full} {
		if _, found := history.Find(want.ID); !found {
			t.Errorf("generation with %d agents was pushed out: %v", want.Agents, history.Entries)
		}
	}
	for step := range uint64(400) {
		add(1002*24*hour+step*hour/3, uint16(1+step%30))
	}
	if len(history.Entries) > maxReadEntries || len(history.Entries) < recentGenerations+hourlyGenerations {
		t.Errorf("%d generations retained", len(history.Entries))
	}
	for index := 1; index < len(history.Entries); index++ {
		if history.Entries[index-1].CapturedAtMs > history.Entries[index].CapturedAtMs {
			t.Fatal("retention changed the publication order")
		}
	}
}

func TestGenerationsRetentionKeepsFiveRecentDistinctGenerations(t *testing.T) {
	var history Catalogue
	var want []string
	for number := uint64(1); number <= 8; number++ {
		next := generationEntry(number, 20, 10)
		next.CapturedAtMs = number
		appendByCount(&history, next)
		if number >= 4 {
			want = append(want, next.ID)
		}
	}
	if got := generationIDs(history.Entries); !reflect.DeepEqual(got, want) {
		t.Fatalf("retained = %v, want %v", got, want)
	}
	before := Catalogue{Entries: append([]Generation(nil), history.Entries...), Protected: history.Protected}
	appendByCount(&history, generationEntry(8, 20, 10))
	if !reflect.DeepEqual(history, before) {
		t.Fatalf("a repeated generation changed the history: %+v", history)
	}
}

// clock_rollback_keeps_five_recent_generations_and_the_protected_baseline
func TestGenerationsClockRollbackKeepsFiveRecentGenerationsAndTheProtectedBaseline(t *testing.T) {
	var history Catalogue
	for number := uint64(1); number <= 200; number++ {
		next := generationEntry(number, 20, 10)
		next.CapturedAtMs = number * 300_000
		appendByCount(&history, next)
	}
	var want []string
	for number := uint64(201); number <= 250; number++ {
		next := generationEntry(number, 1, 1)
		next.CapturedAtMs = 0
		appendByCount(&history, next)
		if number >= 246 {
			want = append(want, next.ID)
		}
	}
	if latest := history.Entries[len(history.Entries)-1]; latest.ID != generationEntry(250, 1, 1).ID ||
		protectedGeneration(t, history).ID != generationEntry(200, 20, 10).ID {
		t.Fatalf("history = %+v", history)
	}
	if got := generationIDs(history.Entries[len(history.Entries)-recentGenerations:]); !reflect.DeepEqual(got, want) {
		t.Fatalf("recent = %v, want %v", got, want)
	}
}

// The generation with the names takes the place and the protection of the one it
// completes, so a restore opens it, a later small save stays the latest, and the
// older generation is still there.
func TestCatalogueFollowKeepsTheChoiceAndTheOlderGeneration(t *testing.T) {
	generation := func(id string, agents uint16, shrink bool) Generation {
		return Generation{ID: id, Panes: 9, Agents: agents, Shrink: shrink}
	}
	named := generation("named", 9, false)
	for _, row := range []struct {
		name      string
		entries   []Generation
		protected string
		want      []string
	}{
		{"the latest", []Generation{generation("first", 4, false), generation("old", 6, false)}, "old", []string{"first", "old", "named"}},
		{"an earlier one", []Generation{generation("old", 6, false), generation("small", 1, true)}, "old", []string{"old", "named", "small"}},
	} {
		catalogue := Catalogue{Entries: row.entries, Protected: &row.protected}
		if !catalogue.follow("old", named) || catalogue.follow("old", named) || catalogue.follow("absent", generation("other", 1, false)) {
			t.Fatalf("%s: a generation is written once, behind the one it completes", row.name)
		}
		var ids []string
		for _, entry := range catalogue.Entries {
			ids = append(ids, entry.ID)
		}
		if preferred, _ := catalogue.Preferred(); !slices.Equal(ids, row.want) || *catalogue.Protected != "named" || preferred.ID != "named" {
			t.Errorf("%s: entries %q, protected %s, preferred %s", row.name, ids, *catalogue.Protected, preferred.ID)
		}
	}
}
