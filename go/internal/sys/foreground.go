//go:build darwin || linux

package sys

// ForegroundProcess is one process that has the keyboard of a terminal.
type ForegroundProcess struct {
	PID, Parent int
	// Name is the kernel's name of the program, which its arguments do not change.
	Name string
	// Leader: its process group is named after it.
	Leader bool
}

// ForegroundProcesses lists the foreground process group of the terminal that
// pid runs on. It starts no program. False: that could not be read, or the
// terminal has no living foreground group at this moment.
func ForegroundProcesses(pid int) ([]ForegroundProcess, bool) {
	if pid <= 0 {
		return nil, false
	}
	found := readForegroundProcesses(pid)
	return found, len(found) != 0
}
