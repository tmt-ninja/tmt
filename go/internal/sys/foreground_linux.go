package sys

import (
	"bytes"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

func readForegroundProcesses(pid int) (found []ForegroundProcess) {
	proc, err := os.Open("/proc")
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
	add := func(one int) {
		if name, state, numbers, ok := read(one); ok && numbers[1] == group && numbers[3] == terminal && state != 'Z' && state != 'X' {
			found = append(found, ForegroundProcess{PID: one, Parent: numbers[0], Name: name, Leader: one == group})
		}
	}
	// The leader first: a short program can end while the others are looked for.
	add(group)
	names, err := proc.Readdirnames(-1)
	if err != nil {
		return nil
	}
	for _, entry := range names {
		if one, err := strconv.Atoi(entry); err == nil && one != group {
			add(one)
		}
	}
	return found
}
