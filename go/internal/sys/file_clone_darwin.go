package sys

import (
	"os"

	"golang.org/x/sys/unix"
)

// CloneFile makes dst in dstDir a copy-on-write clone of the open source
// (fclonefileat). It writes nothing to the source, and dst takes the
// source's mode.
func CloneFile(source *os.File, dstDir *os.File, dst string) error {
	srcConn, err := source.SyscallConn()
	if err != nil {
		return err
	}
	dstConn, err := dstDir.SyscallConn()
	if err != nil {
		return err
	}
	var cloneErr error
	err = srcConn.Control(func(srcFD uintptr) {
		err := dstConn.Control(func(dstFD uintptr) {
			cloneErr = unix.Fclonefileat(int(srcFD), int(dstFD), dst, 0)
		})
		if cloneErr == nil {
			cloneErr = err
		}
	})
	if err != nil {
		return err
	}
	if cloneErr != nil {
		return &os.PathError{Op: "fclonefileat", Path: dst, Err: cloneErr}
	}
	return nil
}
