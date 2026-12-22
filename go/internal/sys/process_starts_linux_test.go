package sys

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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

func TestNativeLinuxProcessStartsKeepStartTicksAcrossClockStep(t *testing.T) {
	const (
		hz       = 100
		baseBoot = 1_700_000_000
		step     = 3600
		ticks    = 12345
	)
	root := t.TempDir()
	pidDir := filepath.Join(root, "42")
	if err := os.Mkdir(pidDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeBoot := func(boot uint64) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, "stat"), fmt.Appendf(nil, "btime %d\n", boot), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writePIDStat := func(pid, parent int, state byte, startTicks uint64) {
		t.Helper()
		line := fmt.Sprintf("%d (worker) %c %d 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 %d 20\n",
			pid, state, parent, startTicks)
		if err := os.WriteFile(filepath.Join(pidDir, "stat"), []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	proc, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer proc.Close()

	read := func() ProcessStart {
		t.Helper()
		starts, ok := readProcessStartsAt(t.Context(), proc, hz, []int{42})
		if !ok || len(starts) != 1 {
			t.Fatalf("readProcessStartsAt = %+v, %v", starts, ok)
		}
		return starts[0]
	}

	writeBoot(baseBoot)
	writePIDStat(42, 1, 'S', ticks)
	first := read()
	if !first.Precise || !first.HasTicks || first.StartTicks != ticks || first.Parent != 1 || first.State != 'S' ||
		first.Seconds != baseBoot+ticks/hz || first.Micros != 450_000 {
		t.Fatalf("initial start = %+v", first)
	}

	// Forward and backward wall-clock steps move btime/Seconds while StartTicks stays fixed.
	for _, delta := range []int64{step, -step} {
		writeBoot(uint64(int64(baseBoot) + delta))
		stepped := read()
		if !stepped.HasTicks || stepped.StartTicks != first.StartTicks || stepped.Micros != first.Micros ||
			stepped.Seconds != uint64(int64(first.Seconds)+delta) ||
			stepped.Parent != first.Parent || stepped.State != first.State {
			t.Fatalf("after clock step %+d: got %+v, initial %+v", delta, stepped, first)
		}
	}

	// A reused PID masked by a backward clock step keeps identical wall-clock
	// Seconds and Micros but changes StartTicks.
	writeBoot(baseBoot - step)
	writePIDStat(42, 1, 'S', ticks+step*hz)
	reused := read()
	if reused.Seconds != first.Seconds || reused.Micros != first.Micros || reused.StartTicks == first.StartTicks {
		t.Fatalf("masked reuse = %+v, initial %+v", reused, first)
	}

	// Changed parent and state are reported verbatim.
	writeBoot(baseBoot)
	writePIDStat(42, 7, 'T', ticks)
	changed := read()
	if changed.Parent != 7 || changed.State != 'T' || changed.StartTicks != ticks {
		t.Fatalf("changed parent/state = %+v", changed)
	}

	// Zero start ticks remain distinguishable from an unset field.
	writePIDStat(42, 1, 'S', 0)
	zero := read()
	if !zero.HasTicks || zero.StartTicks != 0 || zero.Seconds != baseBoot || zero.Micros != 0 {
		t.Fatalf("zero ticks start = %+v", zero)
	}
}
