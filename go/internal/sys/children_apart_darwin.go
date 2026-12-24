package sys

import (
	"os"

	"golang.org/x/sys/unix"
)

// ContinueChildrenApart continues each child of this process that is in another
// process group. It does not ask whether a child is stopped: a stop that is
// still held is dropped by the signal, too.
func ContinueChildrenApart() {
	processes, err := unix.SysctlKinfoProcSlice("kern.proc.uid", os.Geteuid())
	if err != nil {
		return
	}
	own, group := os.Getpid(), unix.Getpgrp()
	for _, process := range processes {
		if int(process.Eproc.Ppid) == own && int(process.Eproc.Pgid) != group {
			_ = unix.Kill(int(process.Proc.P_pid), unix.SIGCONT)
		}
	}
}
