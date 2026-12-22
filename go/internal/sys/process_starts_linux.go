package sys

import (
	"bytes"
	"context"
	"io"
	"math"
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
	return ReadProcessStartsFromProc(ctx, "/proc", hz, pids)
}

// ReadProcessStartsFromProc reads process starts from a procfs-shaped root at
// clock rate hz. Production calls ReadProcessStarts against "/proc".
func ReadProcessStartsFromProc(ctx context.Context, procRoot string, hz uint64, pids []int) ([]ProcessStart, bool) {
	if !validProcessStartRequest(ctx, pids) || hz == 0 {
		return nil, false
	}
	proc, err := os.Open(procRoot)
	if err != nil {
		return nil, false
	}
	defer proc.Close()

	boot, ok := procBootSeconds(readProcEntry(proc, "stat", 1<<20))
	if !ok {
		return nil, false
	}

	return collectProcessStarts(ctx, pids, func(pid int) (ProcessStart, bool) {
		dir, err := OpenEntryNoFollow(proc, strconv.Itoa(pid), unix.O_RDONLY|unix.O_DIRECTORY, 0)
		if err != nil {
			return ProcessStart{}, false
		}
		defer dir.Close()

		parent, state, ticks, ok := parseProcPIDStat(pid, readProcEntry(dir, "stat", 8192))
		if !ok || ticks/hz > math.MaxUint64-boot {
			return ProcessStart{}, false
		}
		// Native process_info.rs: micros from the tick remainder; keep kernel
		// start ticks so native link comparisons do not move with btime.
		return ProcessStart{
			Parent:   parent,
			Seconds:  boot + ticks/hz,
			State:    state,
			Micros:   uint32(ticks % hz * 1_000_000 / hz),
			Precise:  true,
			Ticks:    ticks,
			HasTicks: true,
		}, true
	})
}

func readProcEntry(dir *os.File, name string, limit int64) []byte {
	file, err := OpenEntryNoFollow(dir, name, unix.O_RDONLY, 0)
	if err != nil {
		return nil
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil
	}
	return data
}

func procBootSeconds(data []byte) (uint64, bool) {
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		if value, ok := bytes.CutPrefix(line, []byte("btime ")); ok {
			seconds, err := strconv.ParseUint(string(bytes.TrimSpace(value)), 10, 64)
			return seconds, err == nil
		}
	}
	return 0, false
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

func parseProcPIDStat(pid int, data []byte) (int, byte, uint64, bool) {
	fields := procPIDStatFields(pid, data)
	// The suffix begins at stat field 3 (state); starttime is field 22.
	if len(fields) < 20 || len(fields[0]) != 1 {
		return 0, 0, 0, false
	}
	parent, parentErr := strconv.ParseUint(string(fields[1]), 10, 31)
	ticks, err := strconv.ParseUint(string(fields[19]), 10, 64)
	return int(parent), fields[0][0], ticks, err == nil && parentErr == nil
}

func procPIDStatFields(pid int, data []byte) [][]byte {
	// The command can contain whitespace and parentheses. Only the final
	// closing parenthesis is the delimiter for the remaining numeric fields.
	open := bytes.IndexByte(data, '(')
	close := bytes.LastIndexByte(data, ')')
	if open < 0 || close <= open {
		return nil
	}
	recovered, err := strconv.Atoi(string(bytes.TrimSpace(data[:open])))
	if err != nil || recovered != pid {
		return nil
	}
	return bytes.Fields(data[close+1:])
}
