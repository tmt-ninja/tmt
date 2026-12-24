package sys

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// defaultAction gives a signal its default action. The zero action is SIG_DFL.
func defaultAction(signal syscall.Signal) error {
	var action struct {
		handler, trampoline uintptr
		mask, flags         uint32
	}
	if _, _, err := unix.Syscall(unix.SYS_SIGACTION, uintptr(signal), uintptr(unsafe.Pointer(&action)), 0); err != 0 {
		return err
	}
	return nil
}
