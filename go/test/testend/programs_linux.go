package testend

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
)

func programs() ([]program, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var all []program
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		info, err := entry.Info()
		if err != nil || !own(info) {
			continue
		}
		if p, err := look(pid); err == nil {
			all = append(all, p)
		}
	}
	return all, nil
}

func look(pid int) (program, error) {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return program{}, err
	}
	// The name in parentheses can hold anything. After it come the state, field
	// 3, the parent and, as field 22, the start.
	fields := strings.Fields(string(raw[strings.LastIndexByte(string(raw), ')')+1:]))
	if len(fields) < 20 {
		return program{}, errors.New("unexpected process record")
	}
	parent, err := strconv.Atoi(fields[1])
	return program{pid: pid, parent: parent, start: fields[19], gone: fields[0] == "Z" || fields[0] == "X"}, err
}

func words(pid int) (argv, env []string) {
	read := func(name string) []string {
		raw, _ := os.ReadFile(fmt.Sprintf("/proc/%d/%s", pid, name))
		if len(raw) == 0 {
			return nil
		}
		return strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
	}
	return read("cmdline"), read("environ")
}

func own(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid()
}
