//go:build darwin || linux

package sys

import (
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// OtherReaderPID queries POSIX record locks without acquiring one. F_GETLK
// excludes this process's own locks. Zero means no conflicting reader was seen.
func OtherReaderPID(file *os.File) (int, error) {
	lock := unix.Flock_t{Type: unix.F_WRLCK}
	if err := unix.FcntlFlock(file.Fd(), unix.F_GETLK, &lock); err != nil {
		return 0, err
	}
	if lock.Type != unix.F_RDLCK {
		return 0, nil
	}
	return int(lock.Pid), nil
}

// TryLockExclusive attempts an advisory flock on file without waiting.
// It returns false, nil when another open file description holds the lock.
// Closing file releases a successful lock, provided it has no duplicated descriptors.
func TryLockExclusive(file *os.File) (bool, error) {
	return tryLock(file, syscall.LOCK_EX)
}

// TryLockShared attempts a nonblocking shared flock on file. Contention
// with an exclusive holder returns false, nil. Closing the last descriptor
// for the open file description releases the lock.
func TryLockShared(file *os.File) (bool, error) {
	return tryLock(file, syscall.LOCK_SH)
}

func tryLock(file *os.File, mode int) (bool, error) {
	conn, err := file.SyscallConn()
	if err != nil {
		return false, err
	}
	var lockErr error
	if err := conn.Control(func(fd uintptr) {
		lockErr = syscall.Flock(int(fd), mode|syscall.LOCK_NB)
	}); err != nil {
		return false, err
	}
	if errors.Is(lockErr, syscall.EWOULDBLOCK) || errors.Is(lockErr, syscall.EAGAIN) {
		return false, nil
	}
	return lockErr == nil, lockErr
}

// DuplicateLease borrows an inherited file description without taking ownership
// of the caller's descriptor. Closing the copy leaves the original fence intact.
func DuplicateLease(fd uintptr) (*os.File, error) {
	copyFD, err := unix.FcntlInt(fd, unix.F_DUPFD_CLOEXEC, 3)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(copyFD), "inherited lease"), nil
}
