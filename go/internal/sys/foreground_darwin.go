package sys

import "golang.org/x/sys/unix"

const zombieState = 5 // SZOMB

// The kernel gives the whole group in one call.
func readForegroundProcesses(pid int, _ func(ForegroundProcess) bool) (found []ForegroundProcess) {
	pane, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || int(pane.Proc.P_pid) != pid || pane.Eproc.Tdev == -1 || pane.Eproc.Tpgid <= 0 {
		return nil
	}
	group := pane.Eproc.Tpgid
	rows, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", int(group))
	if err != nil {
		return nil
	}
	for _, row := range rows {
		if row.Eproc.Tdev == pane.Eproc.Tdev && row.Proc.P_stat != zombieState {
			found = append(found, ForegroundProcess{PID: int(row.Proc.P_pid), Parent: int(row.Eproc.Ppid),
				Name: unix.ByteSliceToString(row.Proc.P_comm[:]), Leader: row.Proc.P_pid == group})
		}
	}
	return found
}
