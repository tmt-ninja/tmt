package sys

import (
	"os"

	"golang.org/x/sys/unix"
)

// CloneFileAt makes dst in dstDir a copy-on-write clone of src in srcDir,
// refusing a final link at src. It writes nothing to src.
func CloneFileAt(srcDir *os.File, src string, dstDir *os.File, dst string) error {
	srcConn, err := srcDir.SyscallConn()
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
			cloneErr = unix.Clonefileat(int(srcFD), src, int(dstFD), dst, unix.CLONE_NOFOLLOW)
		})
		if cloneErr == nil {
			cloneErr = err
		}
	})
	if err != nil {
		return err
	}
	if cloneErr != nil {
		return &os.LinkError{Op: "clonefileat", Old: src, New: dst, Err: cloneErr}
	}
	return nil
}
