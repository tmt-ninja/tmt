//go:build darwin || linux

package sys

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// ChildPipesReady polls stdout, stderr and stdin together. A nil file disables
// that entry. The caller owns the pipes and must bound writes to PIPE_BUF.
func ChildPipesReady(stdout, stderr, stdin *os.File, timeout time.Duration) ([3]bool, error) {
	files := [3]*os.File{stdout, stderr, stdin}
	events := [3]int16{unix.POLLIN, unix.POLLIN, unix.POLLOUT}
	fds := [3]unix.PollFd{}
	var ready [3]bool
	for i, event := range events {
		fds[i] = unix.PollFd{Fd: -1, Events: event}
	}
	var poll func(int) error
	poll = func(i int) error {
		if i == len(files) {
			ms := int((timeout + time.Millisecond - 1) / time.Millisecond)
			if _, err := unix.Poll(fds[:], ms); errors.Is(err, unix.EINTR) {
				return nil
			} else if err != nil {
				return err
			}
			for j, fd := range fds {
				if fd.Revents&(unix.POLLERR|unix.POLLNVAL) != 0 {
					return errors.New("child pipe descriptor failed")
				}
				ready[j] = fd.Revents&(events[j]|unix.POLLHUP) != 0
			}
			return nil
		}
		if files[i] == nil {
			return poll(i + 1)
		}
		return controlFile(files[i], func(fd int) error {
			fds[i].Fd = int32(fd)
			return poll(i + 1)
		})
	}
	err := poll(0)
	return ready, err
}
