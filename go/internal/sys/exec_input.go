//go:build darwin || linux

package sys

import (
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// ExecWithInput replaces fd 0 before replacing the current process image.
// The caller must own the invocation and must never resume ordinary work
// after a failed replacement.
func ExecWithInput(path string, args, env []string, input *os.File) error {
	if input != nil {
		if err := unix.Dup2(int(input.Fd()), 0); err != nil {
			return err
		}
	}
	return Exec(path, args, env)
}

// SignalName returns the OS name for a terminating signal.
func SignalName(number int) string {
	return unix.SignalName(syscall.Signal(number))
}

// ErrorNumber reports the OS failure retained in a wrapped error.
func ErrorNumber(err error) (number int, name string, ok bool) {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return 0, "", false
	}
	return int(errno), unix.ErrnoName(errno), true
}
