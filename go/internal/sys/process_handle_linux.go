package sys

import (
	"errors"
	"os"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
)

// PinnedProcess is a Linux kernel handle to one incarnation of a process.
type PinnedProcess struct {
	fd int
}

// PinProcess fails closed if a current kernel process handle is unavailable.
func PinProcess(pid int) (*PinnedProcess, error) {
	fd, err := unix.PidfdOpen(pid, 0)
	if errors.Is(err, unix.ESRCH) {
		return nil, os.ErrProcessDone
	}
	if err != nil {
		return nil, err
	}
	return &PinnedProcess{fd: fd}, nil
}

func (p *PinnedProcess) Close() error {
	return unix.Close(p.fd)
}

// Kill stops the pinned incarnation. It never falls back to a numeric PID.
func (p *PinnedProcess) Kill() error {
	return p.signal(unix.SIGKILL)
}

// Quit requests a Go traceback from this incarnation only.
func (p *PinnedProcess) Quit() error {
	return p.signal(unix.SIGQUIT)
}

func (p *PinnedProcess) signal(sig unix.Signal) error {
	err := unix.PidfdSendSignal(p.fd, sig, nil, 0)
	if errors.Is(err, unix.ESRCH) {
		return nil
	}
	return err
}

// Exited waits at most budget for kernel proof the process has exited.
func (p *PinnedProcess) Exited(budget time.Duration) (bool, error) {
	deadline := time.Now().Add(budget)
	for {
		remaining := max(0, time.Until(deadline))
		millis := int((remaining + time.Millisecond - 1) / time.Millisecond)
		poll := []unix.PollFd{{Fd: int32(p.fd), Events: unix.POLLIN}}
		_, err := unix.Poll(poll, millis)
		if !errors.Is(err, unix.EINTR) {
			return poll[0].Revents&(unix.POLLIN|unix.POLLHUP) != 0, err
		}
		if !time.Now().Before(deadline) {
			return false, nil
		}
	}
}

// ProcessOwner observes the UID reported by procfs.
func ProcessOwner(pid int) (uint32, error) {
	var stat unix.Stat_t
	if err := unix.Stat("/proc/"+strconv.Itoa(pid), &stat); err != nil {
		return 0, err
	}
	return stat.Uid, nil
}
