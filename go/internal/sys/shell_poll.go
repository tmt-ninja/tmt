//go:build darwin || linux

package sys

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// ShellOutputReady polls the shell's owned output pipes together. A nil pipe
// has already reached EOF. EINTR is returned for a retry under the deadline.
func ShellOutputReady(stdout, stderr *os.File, timeout time.Duration) ([2]bool, error) {
	fds := [2]unix.PollFd{{Fd: -1, Events: unix.POLLIN}, {Fd: -1, Events: unix.POLLIN}}
	var ready [2]bool
	poll := func() error {
		ms := int((timeout + time.Millisecond - 1) / time.Millisecond)
		if _, err := unix.Poll(fds[:], ms); err != nil {
			return err
		}
		for i, fd := range fds {
			if fd.Revents&(unix.POLLERR|unix.POLLNVAL) != 0 {
				return errors.New("shell output descriptor failed")
			}
			ready[i] = fd.Revents&(unix.POLLIN|unix.POLLHUP) != 0
		}
		return nil
	}
	stderrPoll := func() error {
		if stderr == nil {
			return poll()
		}
		return controlFile(stderr, func(fd int) error {
			fds[1].Fd = int32(fd)
			return poll()
		})
	}
	if stdout == nil {
		err := stderrPoll()
		return ready, err
	}
	err := controlFile(stdout, func(fd int) error {
		fds[0].Fd = int32(fd)
		return stderrPoll()
	})
	return ready, err
}

// ShellLifelineClosed observes pipe or socket disconnect without consuming
// any bytes from the framed request descriptor or changing its flags.
func ShellLifelineClosed(file *os.File) bool {
	if file == nil {
		return false
	}
	var closed bool
	err := controlFile(file, func(fd int) error {
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		if _, err := unix.Poll(fds, 0); err != nil {
			return err
		}
		flags := fds[0].Revents
		closed = flags&(unix.POLLHUP|unix.POLLERR|unix.POLLNVAL) != 0
		if !closed && flags&unix.POLLIN != 0 {
			var peek [1]byte
			n, _, err := unix.Recvfrom(fd, peek[:], unix.MSG_PEEK|unix.MSG_DONTWAIT)
			closed = err == nil && n == 0
		}
		return nil
	})
	return closed || err != nil && !errors.Is(err, unix.EINTR)
}
