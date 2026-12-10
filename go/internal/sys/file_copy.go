//go:build darwin || linux

package sys

import (
	"os"

	"golang.org/x/sys/unix"
)

// FingerprintAt observes name in dir without following a final link.
func FingerprintAt(dir *os.File, name string) (FileFingerprint, error) {
	conn, err := dir.SyscallConn()
	if err != nil {
		return FileFingerprint{}, err
	}
	var info unix.Stat_t
	var statErr error
	if err := conn.Control(func(fd uintptr) {
		statErr = unix.Fstatat(int(fd), name, &info, unix.AT_SYMLINK_NOFOLLOW)
	}); err != nil {
		return FileFingerprint{}, err
	}
	if statErr != nil {
		return FileFingerprint{}, &os.PathError{Op: "fstatat", Path: name, Err: statErr}
	}
	return fingerprint(info), nil
}

// IsRegular reports a regular file.
func (f FileFingerprint) IsRegular() bool { return f.Mode&unix.S_IFMT == unix.S_IFREG }

// OpenReadOnlyAt opens name in dir for reading, refusing a final link.
// O_NONBLOCK keeps a FIFO swapped in for the file from blocking the open;
// callers fstat the result before reading it.
func OpenReadOnlyAt(dir *os.File, name string) (*os.File, error) {
	conn, err := dir.SyscallConn()
	if err != nil {
		return nil, err
	}
	fd := -1
	var openErr error
	if err := conn.Control(func(dirfd uintptr) {
		fd, openErr = unix.Openat(int(dirfd), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	}); err != nil {
		return nil, err
	}
	if openErr != nil {
		return nil, &os.PathError{Op: "openat", Path: name, Err: openErr}
	}
	return os.NewFile(uintptr(fd), name), nil
}
