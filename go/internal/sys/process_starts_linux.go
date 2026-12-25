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
	return ReadProcessStartsFrom(ctx, "/proc", pids)
}

// ReadProcessStartsFrom is the Linux read over the proc filesystem at root, so
// that tests can control the clock and the process records it sees.
func ReadProcessStartsFrom(ctx context.Context, root string, pids []int) ([]ProcessStart, bool) {
	proc, err := os.Open(root)
	if err != nil {
		return nil, false
	}
	defer proc.Close()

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
	boot, ok := procBootSeconds(readProcEntry(proc, "stat", 1<<20))
	if hz == 0 || !ok {
		return nil, false
	}

	return collectProcessStarts(ctx, pids, func(pid int) (ProcessStart, bool) {
		dir, err := OpenEntryNoFollow(proc, strconv.Itoa(pid), unix.O_RDONLY|unix.O_DIRECTORY, 0)
		if err != nil {
			return ProcessStart{}, false
		}
		defer dir.Close()

		stat := readProcEntry(dir, "stat", 8192)
		parent, state, ticks, ok := parseProcPIDStat(pid, stat)
		if !ok || ticks/hz > math.MaxUint64-boot {
			return ProcessStart{}, false
		}
		// Native process_info.rs: micros from the tick remainder.
		return ProcessStart{Parent: parent, Seconds: boot + ticks/hz, State: state,
			Micros: uint32(ticks % hz * 1_000_000 / hz), Precise: true, Ticks: ticks,
			Terminal: procTerminal(pid, stat), Exiting: state == 'Z' && procThreads(pid, stat) > 1}, true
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

func holdsTerminal(pid int) (held, known bool) {
	proc, err := os.Open("/proc")
	if err != nil {
		return false, false
	}
	defer proc.Close()
	dir, err := OpenEntryNoFollow(proc, strconv.Itoa(pid), unix.O_RDONLY|unix.O_DIRECTORY, 0)
	if err != nil {
		return false, false
	}
	defer dir.Close()
	return procHoldsTerminal(pid, readProcEntry(dir, "stat", 8192))
}

// procHoldsTerminal compares pgrp, stat field 5, with tpgid, field 8.
func procHoldsTerminal(pid int, stat []byte) (held, known bool) {
	fields := procPIDStatFields(pid, stat)
	if len(fields) < 6 || procTerminal(pid, stat) == 0 {
		return false, false
	}
	group, groupErr := strconv.ParseInt(string(fields[2]), 10, 32)
	foreground, err := strconv.ParseInt(string(fields[5]), 10, 32)
	if groupErr != nil || err != nil || group <= 0 || foreground <= 0 {
		return false, false
	}
	return group == foreground, true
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

// procTerminal reads tty_nr, stat field 7: zero without a controlling terminal.
func procTerminal(pid int, data []byte) uint64 {
	fields := procPIDStatFields(pid, data)
	if len(fields) < 5 {
		return 0
	}
	tty, err := strconv.ParseInt(string(fields[4]), 10, 32)
	if err != nil {
		return 0
	}
	return uint64(uint32(tty))
}

// procThreads reads num_threads, stat field 20.
func procThreads(pid int, data []byte) int {
	fields := procPIDStatFields(pid, data)
	if len(fields) < 18 {
		return 0
	}
	threads, err := strconv.Atoi(string(fields[17]))
	if err != nil {
		return 0
	}
	return threads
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
