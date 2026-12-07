package workspace

import (
	"fmt"
	"reflect"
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
	history.append(good)
	for number := uint64(2); number <= 100; number++ {
		history.append(generationEntry(number, 1, 1))
		preferred, found := history.Preferred()
		latest := history.Entries[len(history.Entries)-1]
		if protectedGeneration(t, history) != good || !found || preferred != good || !latest.Shrink || len(history.Entries) > 6 {
			t.Fatalf("after %d: %+v", number, history)
		}
	}
	if len(history.Entries) != 6 || history.Entries[1].ID != generationEntry(96, 1, 1).ID {
		t.Fatalf("retained = %v", generationIDs(history.Entries))
	}
	history.append(generationEntry(101, 20, 10))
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
		history.append(next)
		if protectedGeneration(t, history) != next || history.Entries[len(history.Entries)-1].Shrink {
			t.Fatalf("after %d panes: %+v", count, history)
		}
	}
}

// crash_after_gradual_decline_prefers_the_layout_immediately_before_it
func TestGenerationsCrashAfterGradualDeclinePrefersTheLayoutImmediatelyBeforeIt(t *testing.T) {
	var history Catalogue
	for index, count := range []uint16{20, 18, 16, 14} {
		history.append(generationEntry(uint64(index)+1, count, count))
	}
	before := generationEntry(4, 14, 14)
	history.append(generationEntry(5, 1, 1))
	if preferred, found := history.Preferred(); !history.Entries[len(history.Entries)-1].Shrink || !found || preferred != before {
		t.Fatalf("after the crash: %+v", history)
	}
	for number := uint64(6); number <= 100; number++ {
		history.append(generationEntry(number, 1, 1))
		if preferred, found := history.Preferred(); protectedGeneration(t, history) != before || !found || preferred != before {
			t.Fatalf("after %d: %+v", number, history)
		}
	}
}

// retention_keeps_five_recent_distinct_generations_without_hourly_buckets
func TestGenerationsRetentionKeepsFiveRecentDistinctGenerations(t *testing.T) {
	var history Catalogue
	var want []string
	for number := uint64(1); number <= 8; number++ {
		history.append(generationEntry(number, 20, 10))
		if number >= 4 {
			want = append(want, generationEntry(number, 20, 10).ID)
		}
	}
	if got := generationIDs(history.Entries); !reflect.DeepEqual(got, want) {
		t.Fatalf("retained = %v, want %v", got, want)
	}
	before := Catalogue{Entries: append([]Generation(nil), history.Entries...), Protected: history.Protected}
	history.append(generationEntry(8, 20, 10))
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
		history.append(next)
	}
	var want []string
	for number := uint64(201); number <= 250; number++ {
		next := generationEntry(number, 1, 1)
		next.CapturedAtMs = 0
		history.append(next)
		if number >= 246 {
			want = append(want, next.ID)
		}
	}
	if latest := history.Entries[len(history.Entries)-1]; latest.ID != generationEntry(250, 1, 1).ID ||
		protectedGeneration(t, history).ID != generationEntry(200, 20, 10).ID || len(history.Entries) != 6 {
		t.Fatalf("history = %+v", history)
	}
	if got := generationIDs(history.Entries[1:]); !reflect.DeepEqual(got, want) {
		t.Fatalf("recent = %v, want %v", got, want)
	}
}
