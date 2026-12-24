package sys

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// signalAction reports whether a signal is ignored, and gives it its default
// action on change. The zero action is SIG_DFL.
func signalAction(signal syscall.Signal, change bool) (ignored bool, _ error) {
	// The handler comes first; the rest is larger than any system's action.
	var before [8]uintptr
	var action struct{ handler, flags, restorer, mask uint64 }
	set := unsafe.Pointer(&action)
	if !change {
		set = nil
	}
	_, _, err := unix.RawSyscall6(unix.SYS_RT_SIGACTION, uintptr(signal), uintptr(set), uintptr(unsafe.Pointer(&before)), unsafe.Sizeof(action.mask), 0, 0)
	if err != 0 {
		return false, err
	}
	return before[0] == 1, nil
}
