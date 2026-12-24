package sys

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// defaultAction gives a signal its default action. The zero action is SIG_DFL.
func defaultAction(signal syscall.Signal) error {
	var action struct{ handler, flags, restorer, mask uint64 }
	if _, _, err := unix.RawSyscall6(unix.SYS_RT_SIGACTION, uintptr(signal), uintptr(unsafe.Pointer(&action)), 0, unsafe.Sizeof(action.mask), 0, 0); err != 0 {
		return err
	}
	return nil
}
