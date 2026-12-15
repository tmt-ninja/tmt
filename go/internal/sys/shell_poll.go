//go:build darwin || linux

package sys

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// NonblockingPipe enables single-attempt transfers on an owned pipe end.
func NonblockingPipe(file *os.File) error {
	return controlFile(file, func(fd int) error { return unix.SetNonblock(fd, true) })
}

// PipeReadiness reports which child pipes can make progress, including EOF.
type PipeReadiness struct {
	Stdin, Stdout, Stderr bool
}

// PollChildPipes waits once for all active pipes. Pass nil for a closed end
// or stdin with no pending input. Keep each descriptor pinned through Poll.
func PollChildPipes(stdin, stdout, stderr *os.File, timeout time.Duration) (PipeReadiness, error) {
	files := [...]*os.File{stdin, stdout, stderr}
	fds := [...]unix.PollFd{{Fd: -1, Events: unix.POLLOUT}, {Fd: -1, Events: unix.POLLIN}, {Fd: -1, Events: unix.POLLIN}}
	var poll func(int) error
	poll = func(i int) error {
		if i == len(files) {
			ms := int((timeout + time.Millisecond - 1) / time.Millisecond)
			_, err := unix.Poll(fds[:], ms)
			return err
		}
		if files[i] == nil {
			return poll(i + 1)
		}
		return controlFile(files[i], func(fd int) error {
			fds[i].Fd = int32(fd)
			return poll(i + 1)
		})
	}
	if err := poll(0); err != nil {
		return PipeReadiness{}, err
	}
	for i, fd := range fds {
		// A reader closing stdin reports POLLERR. Let write return EPIPE
		// so capture and framed exchanges can apply their own policies.
		if fd.Revents&unix.POLLNVAL != 0 || i != 0 && fd.Revents&unix.POLLERR != 0 {
			return PipeReadiness{}, errors.New("child pipe descriptor failed")
		}
	}
	return PipeReadiness{Stdin: fds[0].Revents != 0, Stdout: fds[1].Revents != 0, Stderr: fds[2].Revents != 0}, nil
}

// ShellOutputReady polls the shell's owned output pipes together. A nil pipe
// has already reached EOF. EINTR is returned for a retry under the deadline.
func ShellOutputReady(stdout, stderr *os.File, timeout time.Duration) ([2]bool, error) {
	ready, err := PollChildPipes(nil, stdout, stderr, timeout)
	return [2]bool{ready.Stdout, ready.Stderr}, err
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
