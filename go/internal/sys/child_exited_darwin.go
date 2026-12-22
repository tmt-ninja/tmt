package sys

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// x/sys has no waitid for Darwin. P_PID is 1 in <sys/wait.h>, and a
// siginfo_t is 104 bytes that start with si_signo.
func childExitedUnreaped(pid int) bool {
	const waitPID = 1
	var info [16]int64
	_, _, errno := unix.Syscall6(unix.SYS_WAITID, waitPID, uintptr(pid), uintptr(unsafe.Pointer(&info)),
		unix.WEXITED|unix.WNOHANG|unix.WNOWAIT, 0, 0)
	return errno == 0 && *(*int32)(unsafe.Pointer(&info)) == int32(syscall.SIGCHLD)
}
