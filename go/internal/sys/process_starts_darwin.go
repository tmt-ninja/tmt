package sys

import (
	"context"

	"golang.org/x/sys/unix"
)

func readProcessStarts(ctx context.Context, pids []int) ([]ProcessStart, bool) {
	return collectProcessStarts(ctx, pids, readProcessStart)
}

func readProcessStart(pid int) (ProcessStart, bool) {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return ProcessStart{}, false
	}
	return darwinProcessStart(pid, info)
}

func darwinProcessStart(pid int, info *unix.KinfoProc) (ProcessStart, bool) {
	if int(info.Proc.P_pid) != pid || info.Proc.P_starttime.Sec <= 0 {
		return ProcessStart{}, false
	}
	var state byte
	switch info.Proc.P_stat {
	case 2: // SRUN
		state = 'R'
	case 3: // SSLEEP
		state = 'S'
	case 4: // SSTOP
		state = 'T'
	case 5: // SZOMB
		state = 'Z'
	default:
		return ProcessStart{}, false
	}
	start := ProcessStart{Parent: int(info.Eproc.Ppid), Seconds: uint64(info.Proc.P_starttime.Sec), State: state}
	if usec := info.Proc.P_starttime.Usec; usec >= 0 && usec < 1_000_000 {
		start.Micros, start.Precise = uint32(usec), true
	}
	if info.Eproc.Tdev != -1 {
		start.Terminal = uint64(uint32(info.Eproc.Tdev))
	}
	return start, true
}

func holdsTerminal(pid int) (held, known bool) {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || int(info.Proc.P_pid) != pid || info.Eproc.Tdev == -1 || info.Eproc.Pgid <= 0 || info.Eproc.Tpgid <= 0 {
		return false, false
	}
	return info.Eproc.Pgid == info.Eproc.Tpgid, true
}

func processTerminalForeground(pid int, device uint64) bool {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	return err == nil && int(info.Proc.P_pid) == pid && info.Eproc.Pgid > 0 &&
		info.Eproc.Pgid == info.Eproc.Tpgid && info.Eproc.Tdev != -1 &&
		uint64(uint32(info.Eproc.Tdev)) == device
}
