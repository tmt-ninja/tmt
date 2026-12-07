package runtime

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// Native hint_cadence.rs a_hint_shows_once_a_day_for_each_place, with the
// file's exact serde_json bytes.
func TestHintShowsOnceADayForEachPlace(t *testing.T) {
	global := filepath.Join(t.TempDir(), "global")
	steps := []struct {
		hint, place string
		day         uint64
		due         bool
	}{
		{"driver", "/s w1:p1", 100, true},
		{"driver", "/s w1:p1", 100, false},
		// Another place, another hint: each is its own.
		{"driver", "/s w1:p2", 100, true},
		{"other", "/s w1:p1", 100, true},
	}
	for i, step := range steps {
		if got := HintDueToday(global, step.hint, step.place, step.day); got != step.due {
			t.Fatalf("step %d due = %v, want %v", i, got, step.due)
		}
	}
	const today = `{"driver":{"/s w1:p1":100,"/s w1:p2":100},"other":{"/s w1:p1":100}}`
	if body, err := os.ReadFile(filepath.Join(global, HintsFile)); err != nil || string(body) != today {
		t.Fatalf("hints.json = %s (%v), want %s", body, err, today)
	}
	// The next day it shows again, and yesterday's records are dropped.
	if !HintDueToday(global, "driver", "/s w1:p1", 101) {
		t.Fatal("not due the next day")
	}
	const next = `{"driver":{"/s w1:p1":101}}`
	body, err := os.ReadFile(filepath.Join(global, HintsFile))
	if err != nil || string(body) != next {
		t.Fatalf("hints.json = %s (%v), want %s", body, err, next)
	}
	if info, err := os.Stat(filepath.Join(global, HintsFile)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("hints.json mode = %v (%v), want 0600", info.Mode().Perm(), err)
	}
}

// Native unreadable_or_full_state_still_shows_the_hint.
func TestUnreadableOrFullHintStateStillShowsTheHint(t *testing.T) {
	directory := t.TempDir()
	global := filepath.Join(directory, "global")
	if err := os.MkdirAll(global, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(global, HintsFile), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !HintDueToday(global, "driver", "a", 7) || HintDueToday(global, "driver", "a", 7) {
		t.Fatal("an unreadable file must show the hint once and then record it")
	}
	for place := range hintMaxPlaces {
		HintDueToday(global, "driver", fmt.Sprintf("p%d", place), 7)
	}
	// Past the bound the hint shows each time, unrecorded.
	if !HintDueToday(global, "driver", "late", 7) || !HintDueToday(global, "driver", "late", 7) {
		t.Fatal("a full record must still show the hint")
	}
	// No directory to write in: shown, nothing recorded.
	if err := os.WriteFile(filepath.Join(directory, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(directory, "file", "global")
	if !HintDueToday(missing, "driver", "a", 7) || !HintDueToday(missing, "driver", "a", 7) {
		t.Fatal("an unwritable directory must still show the hint")
	}
}

// A document serde would refuse (a null place map, a non-integer day) is
// unreadable state: the hint shows and the file is replaced.
func TestHintStateOfAnotherShapeIsUnreadable(t *testing.T) {
	for _, body := range []string{`{"driver":null}`, `{"driver":{"a":-1}}`, `{"driver":{"a":7.5}}`, `null`, `{"driver":{"a":7}} x`} {
		global := t.TempDir()
		if err := os.WriteFile(filepath.Join(global, HintsFile), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if !HintDueToday(global, "driver", "a", 7) {
			t.Errorf("%s: hint not due", body)
		}
		if got, _ := os.ReadFile(filepath.Join(global, HintsFile)); string(got) != `{"driver":{"a":7}}` {
			t.Errorf("%s: rewritten as %s", body, got)
		}
	}
}
