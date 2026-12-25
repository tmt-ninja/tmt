package sys

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/test/procfixture"
)

func TestLinuxStartComparisonsUseTicksAcrossAClockStep(t *testing.T) {
	const child, parent = 200, 100
	for _, step := range []int64{0, 3, -3} {
		proc := procfixture.New(t)
		proc.Process(parent, 1, 'S', 5_000)
		proc.Process(child, parent, 'S', 5_001)
		read := func(pid int) ProcessStart {
			t.Helper()
			starts, ok := ReadProcessStartsFrom(t.Context(), proc.Root, []int{pid})
			if !ok || len(starts) != 1 {
				t.Fatalf("read of %d = %+v, %v", pid, starts, ok)
			}
			return starts[0]
		}
		first, older := read(child), read(parent)
		proc.StepClock(step)
		again, olderAgain := read(child), read(parent)
		// The derived start keeps its meaning: it follows the wall clock.
		if int64(again.Seconds) != int64(first.Seconds)+step || again.Micros != first.Micros {
			t.Fatalf("step %d: derived start %+v, then %+v", step, first, again)
		}
		if !first.SameStart(again) || !older.SameStart(olderAgain) || first.SameStart(olderAgain) {
			t.Fatalf("step %d: one process does not match itself alone: %+v, %+v, %+v", step, first, again, olderAgain)
		}
		if olderAgain.StartedAfter(first) || older.StartedAfter(again) ||
			!again.StartedAfter(older) || !first.StartedAfter(olderAgain) || first.StartedAfter(again) {
			t.Fatalf("step %d: order followed the clock: %+v, %+v, %+v, %+v", step, first, older, again, olderAgain)
		}
		proc.Process(child, parent, 'S', 5_002)
		if read(child).SameStart(first) {
			t.Fatalf("step %d: a pid reused one tick later matched", step)
		}
	}
}

func TestNativeLinuxStatKeepsTheStartFieldAfterComplexCommand(t *testing.T) {
	const stat = "42 (an ) unusual\n(name)) S " + "1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 12345 20\n"
	parent, state, ticks, ok := parseProcPIDStat(42, []byte(stat))
	if !ok || parent != 1 || state != 'S' || ticks != 12345 {
		t.Fatalf("stat parent and start = %d, %c, %d, %v", parent, state, ticks, ok)
	}
	for _, bad := range []string{stat[:len(stat)-15], strings.Replace(stat, "42", "43", 1), strings.Replace(stat, "12345", "-1", 1)} {
		if _, _, _, ok := parseProcPIDStat(42, []byte(bad)); ok {
			t.Fatalf("admitted invalid stat %q", bad)
		}
	}
}

// A stopped process keeps its terminal unless its shell took it back.
func TestProcHoldsTerminalAlsoWhenStopped(t *testing.T) {
	for stat, want := range map[string][2]bool{
		"42 (a (b) c) T 1 42 7 34816 42 0": {true, true},
		"42 (a (b) c) T 1 42 7 34816 7 0":  {false, true},
		"42 (a (b) c) T 1 42 7 34816 -1 0": {false, false},
		"42 (a (b) c) T 1 42 7 0 42 0":     {false, false},
		"42 (a (b) c) T 1 42":              {false, false},
	} {
		if held, known := procHoldsTerminal(42, []byte(stat)); held != want[0] || known != want[1] {
			t.Errorf("%s: held %v, known %v", stat, held, known)
		}
	}
}
