//go:build darwin || linux

package sys

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// MakeDirectoryEntry and LinkEntry operate only on single names under
// already admitted directories. LinkEntry never replaces a destination.
func MakeDirectoryEntry(dir *os.File, name string, mode os.FileMode) error {
	if !validEntry(name) {
		return os.ErrInvalid
	}
	return withDirectory(dir, func(fd int) error { return unix.Mkdirat(fd, name, uint32(mode.Perm())) })
}

func LinkEntry(dir *os.File, name string, to *os.File, target string) error {
	if !validEntry(name) || !validEntry(target) {
		return os.ErrInvalid
	}
	return withDirectory(dir, func(fd int) error {
		return withDirectory(to, func(other int) error { return unix.Linkat(fd, name, other, target, 0) })
	})
}

func withDirectory(dir *os.File, f func(int) error) error {
	conn, err := dir.SyscallConn()
	if err != nil {
		return err
	}
	var result error
	if err := conn.Control(func(fd uintptr) { result = f(int(fd)) }); err != nil {
		return err
	}
	return result
}

func validEntry(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\x00")
}

// OpenEntryNoFollow opens a single child relative to an already-open
// directory. It does not follow symlinks or wait on a substituted FIFO.
func OpenEntryNoFollow(dir *os.File, name string, flags int, perm os.FileMode) (*os.File, error) {
	if !validEntry(name) {
		return nil, errors.New("invalid directory entry")
	}
	conn, err := dir.SyscallConn()
	if err != nil {
		return nil, err
	}
	var fd int
	var openErr error
	err = conn.Control(func(dirfd uintptr) {
		// macOS answers ENOENT to a creating open that loses a race with
		// another creator. The entry then exists, so the open is tried again;
		// a directory that is really gone still answers ENOENT.
		for range 16 {
			fd, openErr = unix.Openat(int(dirfd), name, flags|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC|unix.O_NOCTTY, uint32(perm.Perm()))
			if openErr != unix.ENOENT || flags&unix.O_CREAT == 0 || flags&unix.O_EXCL != 0 {
				break
			}
		}
	})
	if err != nil {
		return nil, err
	}
	if openErr != nil {
		return nil, &os.PathError{Op: "openat", Path: name, Err: openErr}
	}
	return os.NewFile(uintptr(fd), name), nil
}

// IsSymlinkRefusal reports that an open without following links met a symlink.
func IsSymlinkRefusal(err error) bool { return errors.Is(err, unix.ELOOP) }

// CheckSearchAccess checks execute permission using the effective
// credentials, without opening the path for reading.
func CheckSearchAccess(path string) error {
	const executeAccess = 1 // POSIX X_OK
	if err := unix.Faccessat(unix.AT_FDCWD, path, executeAccess, unix.AT_EACCESS); err != nil {
		return &os.PathError{Op: "faccessat", Path: path, Err: err}
	}
	return nil
}

// CheckWriteAccess uses effective credentials without opening the path.
func CheckWriteAccess(path string) error {
	const writeAccess = 2 // POSIX W_OK
	if err := unix.Faccessat(unix.AT_FDCWD, path, writeAccess, unix.AT_EACCESS); err != nil {
		return &os.PathError{Op: "faccessat", Path: path, Err: err}
	}
	return nil
}

// IsReadOnlyFilesystem reports an operating-system read-only filesystem error.
func IsReadOnlyFilesystem(err error) bool {
	return errors.Is(err, unix.EROFS)
}

// PhysicalWorkingDirectory returns the kernel's current directory without
// consulting the shell's PWD alias.
func PhysicalWorkingDirectory() (string, error) {
	return unix.Getwd()
}

// OpenReadOnlyNoFollow opens a path without following its final component or
// blocking on a substituted FIFO. Parent directories are resolved normally.
func OpenReadOnlyNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_NOCTTY, 0)
}

// SocketConnectionRefused distinguishes an explicit Unix connection refusal
// from errors that grant no evidence about the listener.
func SocketConnectionRefused(err error) bool {
	return errors.Is(err, unix.ECONNREFUSED)
}

// AddressInUse reports a listener bind refused because the address is taken.
func AddressInUse(err error) bool {
	return errors.Is(err, unix.EADDRINUSE)
}

// UnlinkEntry removes a single directory-relative name without following links.
// The directory flag selects rmdir semantics and refuses files and symlinks.
func UnlinkEntry(dir *os.File, name string, directory bool) error {
	if !validEntry(name) {
		return errors.New("invalid directory entry")
	}
	flags := 0
	if directory {
		flags = unix.AT_REMOVEDIR
	}
	conn, err := dir.SyscallConn()
	if err != nil {
		return err
	}
	var unlinkErr error
	if err := conn.Control(func(fd uintptr) {
		unlinkErr = unix.Unlinkat(int(fd), name, flags)
	}); err != nil {
		return err
	}
	if unlinkErr != nil {
		return &os.PathError{Op: "unlinkat", Path: name, Err: unlinkErr}
	}
	return nil
}

// NativeFileErrorText presents the errno and message used by native
// std::io::Error without Go's additional operation and path.
func NativeFileErrorText(err error) string {
	var errno unix.Errno
	if !errors.As(err, &errno) {
		return err.Error()
	}
	text := errno.Error()
	if text != "" {
		text = strings.ToUpper(text[:1]) + text[1:]
	}
	return fmt.Sprintf("%s (os error %d)", text, int(errno))
}

// ErrDiskFull is what a write to a full disk fails with.
var ErrDiskFull error = unix.ENOSPC

// DiskRefuses reports a write to a disk that is full, read-only or over quota.
func DiskRefuses(err error) bool {
	return errors.Is(err, ErrDiskFull) || errors.Is(err, unix.EROFS) || errors.Is(err, unix.EDQUOT)
}
