//go:build darwin || linux

package sys

import (
	"errors"
	"syscall"

	"golang.org/x/sys/unix"
)

// FlockContentionText is FlockErrorText for a lock another holder keeps,
// which TryLockExclusive and TryLockShared report as false without an error.
func FlockContentionText() string { return FlockErrorText(syscall.EAGAIN) }

// FlockErrorText is the text native prints for a failed flock: nix's Display
// of the Errno, "<NAME>: <description>" (nix 0.31.3 errno.rs :178-182), where
// the description is nix's own table and not libc's strerror. For the errnos
// flock(2) documents that table has one entry on every platform nix builds
// for (errno.rs desc :198-240): a held lock is "EAGAIN: Try again" on macOS
// as on Linux, EWOULDBLOCK being the same number as EAGAIN on both.
//
// An errno outside that list is its name with Go's description, which is
// libc's text: nix's table is not copied whole. An error that is no errno is
// its own text.
func FlockErrorText(err error) string {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return err.Error()
	}
	switch errno {
	case syscall.EAGAIN:
		return "EAGAIN: Try again"
	case syscall.EINTR:
		return "EINTR: Interrupted system call"
	case syscall.EBADF:
		return "EBADF: Bad file number"
	case syscall.EINVAL:
		return "EINVAL: Invalid argument"
	case syscall.ENOLCK:
		return "ENOLCK: No record locks available"
	}
	if name := unix.ErrnoName(errno); name != "" {
		return name + ": " + errno.Error()
	}
	return errno.Error()
}
