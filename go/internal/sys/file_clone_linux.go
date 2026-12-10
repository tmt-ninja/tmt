package sys

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// CloneFile makes dst in dstDir a reflink clone of the open source
// (FICLONE, on btrfs, XFS and similar). It writes nothing to the source and
// leaves no dst behind when the volume cannot clone.
func CloneFile(source *os.File, dstDir *os.File, dst string) error {
	conn, err := dstDir.SyscallConn()
	if err != nil {
		return err
	}
	fd := -1
	var openErr error
	if err := conn.Control(func(dirfd uintptr) {
		fd, openErr = unix.Openat(int(dirfd), dst, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	}); err != nil {
		return err
	}
	if openErr != nil {
		return &os.PathError{Op: "openat", Path: dst, Err: openErr}
	}
	target := os.NewFile(uintptr(fd), dst)
	srcConn, err := source.SyscallConn()
	if err != nil {
		return errors.Join(err, target.Close())
	}
	var cloneErr error
	if err := srcConn.Control(func(srcFD uintptr) {
		cloneErr = unix.IoctlFileClone(int(target.Fd()), int(srcFD))
	}); err != nil {
		cloneErr = err
	}
	closeErr := target.Close()
	if cloneErr != nil {
		var removeErr error
		if err := conn.Control(func(dirfd uintptr) { removeErr = unix.Unlinkat(int(dirfd), dst, 0) }); err != nil {
			removeErr = err
		}
		return errors.Join(&os.PathError{Op: "ficlone", Path: dst, Err: cloneErr}, closeErr, removeErr)
	}
	return closeErr
}
