package sys

import (
	"bytes"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

func readForegroundProcesses(pid int, enough func(ForegroundProcess) bool) []ForegroundProcess {
	return readForegroundProcessesFrom("/proc", pid, enough)
}

func readForegroundProcessesFrom(root string, pid int, enough func(ForegroundProcess) bool) (found []ForegroundProcess) {
	proc, err := os.Open(root)
	if err != nil {
		return nil
	}
	defer proc.Close()
	// The fields after the name: state, parent, group, session, terminal and
	// the terminal's foreground group.
	read := func(pid int) (name string, state byte, numbers [5]int, ok bool) {
		dir, err := OpenEntryNoFollow(proc, strconv.Itoa(pid), unix.O_RDONLY|unix.O_DIRECTORY, 0)
		if err != nil {
			return "", 0, numbers, false
		}
		defer dir.Close()
		data := readProcEntry(dir, "stat", 8192)
		fields := procPIDStatFields(pid, data)
		if len(fields) < 6 || len(fields[0]) != 1 {
			return "", 0, numbers, false
		}
		for i := range numbers {
			if numbers[i], err = strconv.Atoi(string(fields[i+1])); err != nil {
				return "", 0, numbers, false
			}
		}
		open, end := bytes.IndexByte(data, '('), bytes.LastIndexByte(data, ')')
		return string(data[open+1 : end]), fields[0][0], numbers, true
	}
	_, _, pane, ok := read(pid)
	terminal, group := pane[3], pane[4]
	if !ok || terminal == 0 || group <= 0 {
		return nil
	}
	member := func(one int) (ForegroundProcess, bool) {
		name, state, numbers, ok := read(one)
		return ForegroundProcess{PID: one, Parent: numbers[0], Name: name, Leader: one == group},
			ok && numbers[1] == group && numbers[3] == terminal && state != 'Z' && state != 'X'
	}
	leader, led := member(group)
	if led {
		found = append(found, leader)
	}
	if !led || enough == nil || !enough(leader) {
		names, err := proc.Readdirnames(-1)
		if err != nil {
			return nil
		}
		for _, entry := range names {
			if one, err := strconv.Atoi(entry); err == nil && one != group {
				if process, ok := member(one); ok {
					found = append(found, process)
				}
			}
		}
	}
	// The list took time: it counts only while the same group with the same
	// leader is still in front.
	_, _, pane, ok = read(pid)
	last, leads := member(group)
	if !ok || pane[3] != terminal || pane[4] != group || leads != led || led && last != leader {
		return nil
	}
	return found
}
