//go:build amd64 || arm64

package sys

import (
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Linux gets its own SIGTSTP handler, which the Go runtime does not know.
//
// The runtime gives each signal it handles its default action in a new child,
// before the child's program runs. A Ctrl-Z then stops the child there, and with
// it the thread that waits in vfork. That thread blocks every signal and holds
// its processor, so this process cannot stop, and no goroutine can continue the
// child once the garbage collector wants all processors.
//
// The child keeps a handler that the runtime does not know, so it does not stop,
// and exec gives its program the default action. The handler writes to an
// eventfd, but not in the child: there the number can already be another file.
var (
	suspendPID, suspendFD int32
	// Set by the assembly: suspendHandler and suspendRestorer.
	suspendHandlerPC, suspendRestorerPC uintptr
)

// Flags of the kernel's sigaction, which x/sys/unix does not have.
const saOnStack, saRestart, saRestorer = 0x08000000, 0x10000000, 0x04000000

// suspendAction is the kernel's sigaction on amd64 and arm64.
type suspendAction struct {
	handler, flags, restorer uintptr
	mask                     uint64
}

func catchSuspend() (next func() bool, _ error) {
	var before suspendAction
	if err := setStopAction(nil, &before); err != nil || before.handler == 1 {
		return nil, err
	}
	fd, err := unix.Eventfd(0, unix.EFD_CLOEXEC|unix.EFD_NONBLOCK)
	if err != nil {
		return nil, err
	}
	requests := os.NewFile(uintptr(fd), "suspend")
	suspendPID, suspendFD = int32(os.Getpid()), int32(fd)
	recatchSuspend()
	return func() bool {
		var count [8]byte
		if _, err := requests.Read(count[:]); err != nil {
			_ = uncatchSuspend()
			return false
		}
		return true
	}, nil
}

func recatchSuspend() {
	action := suspendAction{
		handler: suspendHandlerPC,
		// Go needs its signal stack for every handler. A child has it too: the
		// thread that owns it waits meanwhile.
		flags: saOnStack | saRestart,
		mask:  ^uint64(0),
	}
	if runtime.GOARCH == "amd64" {
		action.flags |= saRestorer
		action.restorer = suspendRestorerPC
	}
	_ = setStopAction(&action, nil)
}

// uncatchSuspend sets the zero action, which is SIG_DFL.
func uncatchSuspend() error { return setStopAction(&suspendAction{}, nil) }

func setStopAction(action, before *suspendAction) error {
	_, _, err := unix.RawSyscall6(unix.SYS_RT_SIGACTION, uintptr(unix.SIGTSTP), uintptr(unsafe.Pointer(action)), uintptr(unsafe.Pointer(before)), unsafe.Sizeof(action.mask), 0, 0)
	if err != 0 {
		return err
	}
	return nil
}
