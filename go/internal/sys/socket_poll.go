//go:build darwin || linux

package sys

import (
	"errors"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

type SocketInterest struct{ Read, Write bool }

// PollSockets keeps both file descriptions pinned for one bounded poll.
// A hangup is readable so the owner can drain queued bytes before EOF.
func PollSockets(left, right syscall.Conn, interest [2]SocketInterest, wait time.Duration) ([2]SocketInterest, error) {
	var ready [2]SocketInterest
	a, err := left.SyscallConn()
	if err != nil {
		return ready, err
	}
	b, err := right.SyscallConn()
	if err != nil {
		return ready, err
	}
	var poll [2]unix.PollFd
	for i, want := range interest {
		if want.Read {
			poll[i].Events |= unix.POLLIN
		}
		if want.Write {
			poll[i].Events |= unix.POLLOUT
		}
	}
	var inner, failed error
	err = a.Control(func(l uintptr) {
		inner = b.Control(func(r uintptr) {
			poll[0].Fd = int32(l)
			poll[1].Fd = int32(r)
			for i := range poll {
				if poll[i].Events == 0 {
					poll[i].Fd = -1
				}
			}
			_, failed = unix.Poll(poll[:], int(max(0, wait.Milliseconds())))
		})
	})
	if err != nil || inner != nil {
		return ready, errors.Join(err, inner)
	}
	if errors.Is(failed, unix.EINTR) {
		return ready, nil
	}
	if failed != nil {
		return ready, failed
	}
	for i, p := range poll {
		if p.Revents&unix.POLLNVAL != 0 {
			return ready, unix.EBADF
		}
		ready[i].Read = interest[i].Read && p.Revents&(unix.POLLIN|unix.POLLHUP|unix.POLLERR) != 0
		ready[i].Write = interest[i].Write && p.Revents&(unix.POLLOUT|unix.POLLHUP|unix.POLLERR) != 0
	}
	return ready, nil
}

const ErrSocketReset = unix.ECONNRESET
