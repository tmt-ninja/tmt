//go:build darwin || linux

package sys

import (
	"errors"
	"syscall"

	"golang.org/x/sys/unix"
)

// WriteUnixSocket waits for one writable opportunity and returns the bytes
// accepted by that write. The caller owns deadline and frame serialization.
func WriteUnixSocket(socket syscall.Conn, data []byte) (int, error) {
	descriptor, err := socket.SyscallConn()
	if err != nil {
		return 0, err
	}
	var n int
	var writeErr error
	err = descriptor.Write(func(fd uintptr) bool {
		for {
			n, writeErr = unix.Write(int(fd), data)
			if !errors.Is(writeErr, unix.EINTR) {
				break
			}
		}
		return !errors.Is(writeErr, unix.EAGAIN) && !errors.Is(writeErr, unix.EWOULDBLOCK)
	})
	if err != nil {
		return 0, err
	}
	return max(n, 0), writeErr
}
