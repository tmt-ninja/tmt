package sys

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// CloneFileAt makes dst in dstDir a reflink clone of src in srcDir
// (FICLONE, on btrfs, XFS and similar), refusing a final link at src. It
// writes nothing to src and leaves no dst behind when the volume cannot
// clone.
func CloneFileAt(srcDir *os.File, src string, dstDir *os.File, dst string) (err error) {
	source, err := OpenReadOnlyAt(srcDir, src)
	if err != nil {
		return err
	}
	defer source.Close()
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
	cloneErr := unix.IoctlFileClone(int(target.Fd()), int(source.Fd()))
	err = errors.Join(cloneErr, target.Close())
	if cloneErr != nil {
		var removeErr error
		if err := conn.Control(func(dirfd uintptr) { removeErr = unix.Unlinkat(int(dirfd), dst, 0) }); err != nil {
			removeErr = err
		}
		return errors.Join(&os.LinkError{Op: "ficlone", Old: src, New: dst, Err: cloneErr}, removeErr)
	}
	return err
}
