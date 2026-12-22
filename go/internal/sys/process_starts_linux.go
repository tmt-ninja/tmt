package sys

import (
	"bytes"
	"context"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

// AT_CLKTCK is the process clock rate in the Linux ELF auxiliary vector.
const clockTickKey = 17

func readProcessStarts(ctx context.Context, pids []int) ([]ProcessStart, bool) {
	aux, err := unix.Auxv()
	if err != nil {
		return nil, false
	}
	var hz uint64
	for _, entry := range aux {
		if entry[0] == clockTickKey {
			hz = uint64(entry[1])
			break
		}
	}
	return ReadProcStarts(ctx, "/proc", hz, pids)
}

func processTerminalForeground(pid int, device uint64) bool {
	if device == 0 {
		return false
	}
	proc, err := os.Open("/proc")
	if err != nil {
		return false
	}
	defer proc.Close()
	dir, err := OpenEntryNoFollow(proc, strconv.Itoa(pid), unix.O_RDONLY|unix.O_DIRECTORY, 0)
	if err != nil {
		return false
	}
	defer dir.Close()
	major, minor := unix.Major(device), unix.Minor(device)
	statDevice := (major&0xfff)<<8 | minor&0xff | (minor&0xfff00)<<12
	return procTerminalForeground(pid, readProcEntry(dir, "stat", 8192), statDevice)
}

func procTerminalForeground(pid int, data []byte, device uint32) bool {
	fields := procPIDStatFields(pid, data)
	if len(fields) < 6 || len(fields[0]) != 1 || !bytes.ContainsRune([]byte("RSID"), rune(fields[0][0])) {
		return false
	}
	group, groupErr := strconv.ParseInt(string(fields[2]), 10, 32)
	tty, ttyErr := strconv.ParseInt(string(fields[4]), 10, 32)
	foreground, foregroundErr := strconv.ParseInt(string(fields[5]), 10, 32)
	return groupErr == nil && ttyErr == nil && foregroundErr == nil && group > 0 && group == foreground &&
		device != 0 && uint32(tty) == device
}
