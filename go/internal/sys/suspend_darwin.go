package sys

import (
	"os"
	"os/signal"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

var suspendRequests = make(chan os.Signal, 1)

func catchSuspend() (next func() bool, _ error) {
	if ignored, err := stopAction(false); err != nil || ignored {
		return nil, err
	}
	recatchSuspend()
	return func() bool { <-suspendRequests; return true }, nil
}

func recatchSuspend() { signal.Notify(suspendRequests, syscall.SIGTSTP) }

func uncatchSuspend() error {
	// Go keeps its handler for a signal that was caught once, and then drops it.
	// Ignore takes the handler away, so that the next Notify installs it again.
	signal.Ignore(syscall.SIGTSTP)
	_, err := stopAction(true)
	return err
}

// stopAction reports whether SIGTSTP is ignored, and gives it its default
// action on change. The zero action is SIG_DFL.
func stopAction(change bool) (ignored bool, _ error) {
	// The handler comes first; the rest is larger than any system's action.
	var before [8]uintptr
	var action struct {
		handler, trampoline uintptr
		mask, flags         uint32
	}
	set := unsafe.Pointer(&action)
	if !change {
		set = nil
	}
	_, _, err := unix.Syscall(unix.SYS_SIGACTION, uintptr(syscall.SIGTSTP), uintptr(set), uintptr(unsafe.Pointer(&before)))
	if err != 0 {
		return false, err
	}
	return before[0] == 1, nil
}
