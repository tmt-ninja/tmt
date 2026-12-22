package sys

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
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

func writeFakeProcStat(t *testing.T, procRoot string, btime uint64) {
	t.Helper()
	body := fmt.Sprintf("cpu  0 0 0 0 0 0 0 0 0 0\nbtime %d\n", btime)
	if err := os.WriteFile(filepath.Join(procRoot, "stat"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeFakePIDStat(t *testing.T, procRoot string, pid, parent int, state byte, ticks uint64) {
	t.Helper()
	dir := filepath.Join(procRoot, strconv.Itoa(pid))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	line := fmt.Sprintf("%d (proc) %c %d 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 %d 20\n",
		pid, state, parent, ticks)
	if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReadProcessStartsFromProcSurvivesWallClockStep(t *testing.T) {
	const hz = 100
	procRoot := t.TempDir()
	writeFakeProcStat(t, procRoot, 1_700_000_000)
	writeFakePIDStat(t, procRoot, 1000, 900, 'S', 40_050)
	writeFakePIDStat(t, procRoot, 900, 1, 'S', 30_025)
	writeFakePIDStat(t, procRoot, 700, 1, 'S', 0)

	first, ok := ReadProcessStartsFromProc(t.Context(), procRoot, hz, []int{1000, 900, 700})
	if !ok || len(first) != 3 {
		t.Fatalf("first read = %+v, %v", first, ok)
	}
	if !first[0].HasTicks || first[0].Ticks != 40_050 || first[0].Seconds != 1_700_000_400 || first[0].Micros != 500_000 {
		t.Fatalf("unexpected first child start: %+v", first[0])
	}
	if !first[2].HasTicks || first[2].Ticks != 0 {
		t.Fatalf("tick-zero process did not preserve HasTicks: %+v", first[2])
	}

	// Step btime forward by 1 hour: wall-clock Seconds moves, kernel ticks do not.
	writeFakeProcStat(t, procRoot, 1_700_003_600)
	forward, ok := ReadProcessStartsFromProc(t.Context(), procRoot, hz, []int{1000, 900, 700})
	if !ok || len(forward) != 3 {
		t.Fatalf("forward read = %+v, %v", forward, ok)
	}
	if forward[0].Seconds == first[0].Seconds {
		t.Fatal("forward btime step did not move Seconds")
	}
	for i := range first {
		if !first[i].SameStart(forward[i]) {
			t.Fatalf("index %d did not match after forward step: %+v vs %+v", i, first[i], forward[i])
		}
	}
	// Parent read after forward step has a larger wall-clock Seconds than child
	// read before the step, yet parent still started before child in ticks.
	if forward[1].Seconds <= first[0].Seconds {
		t.Fatalf("expected parent wall-clock %d > child %d", forward[1].Seconds, first[0].Seconds)
	}
	if forward[1].StartedAfter(first[0]) {
		t.Fatalf("parent %+v falsely reported StartedAfter child %+v", forward[1], first[0])
	}

	// Step btime backward by 1 hour.
	writeFakeProcStat(t, procRoot, 1_699_996_400)
	backward, ok := ReadProcessStartsFromProc(t.Context(), procRoot, hz, []int{1000})
	if !ok || len(backward) != 1 || backward[0].Seconds == first[0].Seconds || !first[0].SameStart(backward[0]) {
		t.Fatalf("backward step read = %+v, %v", backward, ok)
	}

	// Reused PID whose ticks increased by 3600s while btime stepped backward by
	// 3600s: wall-clock Seconds and Micros match first[0], yet SameStart must refuse.
	writeFakePIDStat(t, procRoot, 1000, 900, 'S', 400_050)
	reused, ok := ReadProcessStartsFromProc(t.Context(), procRoot, hz, []int{1000})
	if !ok || len(reused) != 1 {
		t.Fatalf("reused read = %+v, %v", reused, ok)
	}
	if reused[0].Seconds != first[0].Seconds || reused[0].Micros != first[0].Micros {
		t.Fatalf("expected compensating btime to match wall-clock: %+v vs %+v", reused[0], first[0])
	}
	if first[0].SameStart(reused[0]) {
		t.Fatalf("reused PID with compensating btime falsely matched: %+v vs %+v", first[0], reused[0])
	}
}
