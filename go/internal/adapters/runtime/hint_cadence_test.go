package runtime

import (
	"fmt"
	"os"
	"os/exec"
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

// The six behaviours of native hint_cadence.rs due_today, one subtest each,
// with the bytes they leave: the bound and the pruning decide the file both
// runtimes share.
func TestHintCadenceBehaviours(t *testing.T) {
	read := func(t *testing.T, global string) string {
		t.Helper()
		body, err := os.ReadFile(filepath.Join(global, HintsFile))
		if err != nil {
			return "<unreadable>"
		}
		return string(body)
	}
	seed := func(t *testing.T, body string) string {
		t.Helper()
		global := t.TempDir()
		if err := os.WriteFile(filepath.Join(global, HintsFile), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return global
	}
	t.Run("once a day for a place", func(t *testing.T) {
		global := filepath.Join(t.TempDir(), "made", "global")
		if !HintDueToday(global, "h", "a", 9) || HintDueToday(global, "h", "a", 9) || HintDueToday(global, "h", "a", 9) {
			t.Fatal("due once, then not again that day")
		}
		if got := read(t, global); got != `{"h":{"a":9}}` {
			t.Fatalf("record = %s", got)
		}
	})
	t.Run("another place or hint is its own", func(t *testing.T) {
		global := seed(t, `{"h":{"a":9}}`)
		if !HintDueToday(global, "h", "b", 9) || !HintDueToday(global, "g", "a", 9) || HintDueToday(global, "h", "b", 9) {
			t.Fatal("each place and each hint is due once")
		}
		// Sorted keys at both levels, as serde writes a BTreeMap.
		if got := read(t, global); got != `{"g":{"a":9},"h":{"a":9,"b":9}}` {
			t.Fatalf("record = %s", got)
		}
	})
	t.Run("the next day drops every older record", func(t *testing.T) {
		// Another hint's stale places go too, and a hint left without
		// places loses its key; a record dated in the future is not today's.
		global := seed(t, `{"g":{"x":8},"h":{"a":8,"b":9,"c":10},"k":{"y":9}}`)
		if !HintDueToday(global, "h", "a", 9) {
			t.Fatal("yesterday's place is due today")
		}
		if got := read(t, global); got != `{"h":{"a":9,"b":9},"k":{"y":9}}` {
			t.Fatalf("record = %s", got)
		}
		if HintDueToday(global, "h", "b", 9) {
			t.Fatal("today's place was kept, so it is not due")
		}
	})
	t.Run("unreadable or invalid state is empty", func(t *testing.T) {
		big := `{"h":{"a":9},"pad":{"` + fmt.Sprintf("%0*d", hintReadLimit, 0) + `":9}}`
		for name, body := range map[string]string{"not json": "not json", "empty": "", "array": `[]`,
			"string day": `{"h":{"a":"9"}}`, "over the read limit": big} {
			global := seed(t, body)
			if !HintDueToday(global, "h", "a", 9) {
				t.Errorf("%s: recorded place was honoured", name)
			}
			if got := read(t, global); got != `{"h":{"a":9}}` {
				t.Errorf("%s: record = %.80s", name, got)
			}
		}
		// A link is not followed: its target's record does not count and
		// the link is replaced by a private file.
		target := seed(t, `{"h":{"a":9}}`)
		global := t.TempDir()
		if err := os.Symlink(filepath.Join(target, HintsFile), filepath.Join(global, HintsFile)); err != nil {
			t.Fatal(err)
		}
		if !HintDueToday(global, "h", "a", 9) {
			t.Fatal("a linked record was honoured")
		}
		if info, err := os.Lstat(filepath.Join(global, HintsFile)); err != nil || !info.Mode().IsRegular() {
			t.Fatalf("the link was not replaced: %v %v", info, err)
		}
		// Anything but a regular file is refused before it is read (native
		// bounded_file.rs): a FIFO with no writer is not waited on and is
		// replaced; a directory cannot be replaced, so the hint shows again.
		global = t.TempDir()
		if out, err := exec.CommandContext(t.Context(), "/usr/bin/mkfifo", "-m", "600", filepath.Join(global, HintsFile)).CombinedOutput(); err != nil {
			t.Fatalf("mkfifo: %v %s", err, out)
		}
		if !HintDueToday(global, "h", "a", 9) || HintDueToday(global, "h", "a", 9) {
			t.Fatal("a FIFO is unreadable state, replaced by the record")
		}
		if got := read(t, global); got != `{"h":{"a":9}}` {
			t.Fatalf("record over the FIFO = %s", got)
		}
		global = t.TempDir()
		if err := os.Mkdir(filepath.Join(global, HintsFile), 0o700); err != nil {
			t.Fatal(err)
		}
		if !HintDueToday(global, "h", "a", 9) || !HintDueToday(global, "h", "a", 9) {
			t.Fatal("a directory in the record's place still shows the hint")
		}
	})
	t.Run("past 256 places the hint shows unrecorded", func(t *testing.T) {
		global := t.TempDir()
		for place := range hintMaxPlaces {
			if !HintDueToday(global, "h", fmt.Sprintf("p%03d", place), 9) {
				t.Fatalf("place %d not due", place)
			}
		}
		full := read(t, global)
		if !HintDueToday(global, "h", "late", 9) || !HintDueToday(global, "h", "late", 9) {
			t.Fatal("past the bound the hint shows every time")
		}
		if got := read(t, global); got != full {
			t.Fatal("past the bound the record changed")
		}
		// The bound is per hint: another hint still records, and a recorded
		// place of the full hint stays silent.
		if !HintDueToday(global, "g", "late", 9) || HintDueToday(global, "g", "late", 9) || HintDueToday(global, "h", "p000", 9) {
			t.Fatal("the bound is per hint")
		}
	})
	t.Run("a failed write only shows it again", func(t *testing.T) {
		directory := t.TempDir()
		if err := os.WriteFile(filepath.Join(directory, "file"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		global := filepath.Join(directory, "file", "global")
		if !HintDueToday(global, "h", "a", 9) || !HintDueToday(global, "h", "a", 9) {
			t.Fatal("an unwritable directory still shows the hint")
		}
		entries, err := os.ReadDir(directory)
		if err != nil || len(entries) != 1 {
			t.Fatalf("left behind: %v %v", entries, err)
		}
	})
}
