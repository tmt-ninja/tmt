package sys

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// TestForegroundProcessesCountOnlyWhatIsStillInFront changes a copy of /proc
// after the leader was read.
func TestForegroundProcessesCountOnlyWhatIsStillInFront(t *testing.T) {
	const pane, leader, tool, shell = 100, 200, 201, 100
	for name, change := range map[string]func(stat func(pid int, name string, state byte, group, front int), gone func(pid int)){
		"nothing changes": nil,
		"the leader ended and the shell is in front": func(stat func(int, string, byte, int, int), gone func(int)) {
			gone(leader)
			stat(pane, "bash", 'S', shell, shell)
		},
		"another group is in front": func(stat func(int, string, byte, int, int), _ func(int)) {
			stat(pane, "bash", 'S', shell, shell)
		},
		"the leader is gone": func(_ func(int, string, byte, int, int), gone func(int)) { gone(leader) },
		"the leader is a zombie": func(stat func(int, string, byte, int, int), _ func(int)) {
			stat(leader, "agent", 'Z', leader, leader)
		},
		"the leader became a shell": func(stat func(int, string, byte, int, int), _ func(int)) {
			stat(leader, "bash", 'S', leader, leader)
		},
	} {
		for _, alone := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, leader alone %v", name, alone), func(t *testing.T) {
				root := t.TempDir()
				stat := func(pid int, name string, state byte, group, front int) {
					dir := filepath.Join(root, strconv.Itoa(pid))
					if err := os.MkdirAll(dir, 0o755); err != nil {
						t.Fatal(err)
					}
					line := fmt.Sprintf("%d (%s) %c 100 %d 100 34816 %d 0 0\n", pid, name, state, group, front)
					if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(line), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				gone := func(pid int) {
					if err := os.RemoveAll(filepath.Join(root, strconv.Itoa(pid))); err != nil {
						t.Fatal(err)
					}
				}
				stat(pane, "bash", 'S', shell, leader)
				stat(leader, "agent", 'S', leader, leader)
				stat(tool, "sh", 'S', leader, leader)
				asked := 0
				found := readForegroundProcessesFrom(root, pane, func(one ForegroundProcess) bool {
					asked++
					if one.PID != leader || one.Name != "agent" || !one.Leader {
						t.Fatalf("the leader was read as %+v", one)
					}
					if change != nil {
						change(stat, gone)
					}
					return alone
				})
				want := 0
				if change == nil {
					want = 2
					if alone {
						want = 1
					}
				}
				if asked != 1 || len(found) != want {
					t.Fatalf("asked %d times, found %+v, want %d", asked, found, want)
				}
			})
		}
	}
}
