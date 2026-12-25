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
// terminal has no living foreground group at this moment. When enough says that
// the leader alone answers the question, the others may be left out.
func ForegroundProcesses(pid int, enough func(leader ForegroundProcess) bool) ([]ForegroundProcess, bool) {
	if pid <= 0 {
		return nil, false
	}
	found := readForegroundProcesses(pid, enough)
	return found, len(found) != 0
}
