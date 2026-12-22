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

// A wall-clock step moves btime, and with it the printed start, but never the
// kernel's own start of a live process.
func TestLinuxStartTicksSurviveAClockStep(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "42"), 0o700); err != nil {
		t.Fatal(err)
	}
	row := "42 (agent) S 7" + strings.Repeat(" 0", 17) + " 12345 0\n"
	if err := os.WriteFile(filepath.Join(root, "42", "stat"), []byte(row), 0o600); err != nil {
		t.Fatal(err)
	}
	read := func(btime uint64) ProcessStart {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, "stat"), fmt.Appendf(nil, "cpu 0\nbtime %d\n", btime), 0o600); err != nil {
			t.Fatal(err)
		}
		starts, ok := ReadProcessStartsFrom(t.Context(), root, []int{42})
		if !ok || len(starts) != 1 || starts[0].Ticks != 12345 || !starts[0].Precise || starts[0].Parent != 7 {
			t.Fatalf("starts = %+v, %v", starts, ok)
		}
		return starts[0]
	}
	const btime = 1_700_000_000
	before := read(btime)
	for _, step := range []int64{3600, -3600} {
		after := read(uint64(btime + step))
		if int64(after.Seconds)-int64(before.Seconds) != step {
			t.Fatalf("step %d moved the printed start from %d to %d", step, before.Seconds, after.Seconds)
		}
	}
}
