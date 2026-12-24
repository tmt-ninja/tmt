package sys

import (
	"bytes"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

// ContinueChildrenApart does nothing here: SuspendWhenFree leaves no start open.
func ContinueChildrenApart() {}

// ContinueHeldStarts continues each child that was stopped before its program
// runs. Until then this process cannot stop either, and no shell gets its
// terminal back: the thread that starts the program waits in vfork. Such a
// child still has this process's memory, and so its command line.
func ContinueHeldStarts() {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return
	}
	own, _ := os.ReadFile("/proc/self/cmdline")
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		stat, err := os.ReadFile("/proc/" + entry.Name() + "/stat")
		if err != nil {
			continue
		}
		parent, state, _, ok := parseProcPIDStat(pid, stat)
		if !ok || parent != os.Getpid() || state != 'T' {
			continue
		}
		if line, err := os.ReadFile("/proc/" + entry.Name() + "/cmdline"); err == nil && bytes.Equal(line, own) {
			_ = unix.Kill(pid, unix.SIGCONT)
		}
	}
}
