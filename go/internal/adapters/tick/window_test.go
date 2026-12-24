package tick

import "testing"

func TestClockWindowUsesOneAdmissionAcrossRollback(t *testing.T) {
	w, err := NewWindow(120_500, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		at    uint64
		admit bool
	}{
		{120_500, true}, {120_501, false}, {60_000, false}, {179_999, false},
		{180_000, true}, {0, false}, {180_000, false}, {240_000, true},
	} {
		if got := w.BeginMinute(step.at); got != step.admit {
			t.Errorf("time %d admitted = %t, want %t", step.at, got, step.admit)
		}
	}
}

func TestClockWindowKeepsUnreachedTimesAndForgetsThemOnRollback(t *testing.T) {
	for _, foreground := range []bool{false, true} {
		w, err := NewWindow(600_000, foreground)
		if err != nil {
			t.Fatal(err)
		}
		start := int64(540_000)
		if foreground {
			start = 600_000
		}
		from := func(id string, want int64, waits bool) {
			t.Helper()
			if got, waiting := w.from(id); got != want || waiting != waits {
				t.Errorf("foreground=%v job %s: from %d %v, want %d %v", foreground, id, got, waiting, want, waits)
			}
		}
		observe := func(at uint64) {
			t.Helper()
			if err := w.Observe(at); err != nil {
				t.Fatal(err)
			}
		}
		observe(600_500)
		from("a", start, true)
		w.looked["a"] = 600_500
		observe(1_200_000) // the round goes on after a stall
		from("a", 600_500, false)
		from("b", start, true)
		w.looked["b"] = 1_200_000
		w.endRound()
		observe(1_201_000)
		from("a", 600_500, true)
		from("new", 600_500, true)
		observe(1_000_000) // the clock went back
		from("b", 1_000_000, true)
	}
}
