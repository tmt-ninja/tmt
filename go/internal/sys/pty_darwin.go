package sys

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

const setPTYSettingsRequest = unix.TIOCSETA

func openPTYSlave(master int) (int, string, error) {
	if err := unix.IoctlSetInt(master, unix.TIOCPTYGRANT, 0); err != nil {
		return -1, "", err
	}
	if err := unix.IoctlSetInt(master, unix.TIOCPTYUNLK, 0); err != nil {
		return -1, "", err
	}
	// TIOCPTYGNAME returns the allocated slave path in a 128-byte buffer.
	var path [128]byte
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(master), unix.TIOCPTYGNAME, uintptr(unsafe.Pointer(&path[0])))
	if errno != 0 {
		return -1, "", errno
	}
	name := unix.ByteSliceToString(path[:])
	fd, err := unix.Open(name, unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	return fd, name, err
}

// Darwin WIFCONTINUED encodes SIGCONT in the stop word. Go's shared BSD
// decoder checks SIGSTOP instead, so use Darwin's native macro here.
func ptyWaitContinued(status syscall.WaitStatus) bool {
	return status&0x7f == 0x7f && status>>8 == syscall.WaitStatus(syscall.SIGCONT)
}
