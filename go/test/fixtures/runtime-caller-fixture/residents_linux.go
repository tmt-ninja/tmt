package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

var errCleanupInput = errors.New("Invalid cleanup request.")

// Pin every process before validating the launch session, start token, UID
// and sandbox root. Refuse the entire set before sending any signal if a
// living process fails proof. A pidfd prevents signaling a recycled PID.
func stopResidents(args []string) error {
	if len(args) < 3 || !filepath.IsAbs(args[0]) {
		return errCleanupInput
	}
	budget, err := strconv.ParseUint(args[2], 10, 64)
	if err != nil || budget == 0 || budget > 1000 {
		return errCleanupInput
	}
	deadline := time.Now().Add(time.Duration(budget) * time.Millisecond)
	var targets []int
	defer func() {
		for _, fd := range targets {
			_ = unix.Close(fd)
		}
	}()
	for _, arg := range args[3:] {
		pidText, start, ok := strings.Cut(arg, ":")
		pid, err := strconv.ParseInt(pidText, 10, 32)
		if !ok || err != nil || pid <= 1 {
			return errCleanupInput
		}
		fd, err := unix.PidfdOpen(int(pid), 0)
		if errors.Is(err, unix.ESRCH) {
			continue
		}
		if err != nil {
			return err
		}
		if err := verifyResident(int(pid), args[0], args[1], start); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				exited, _ := residentExited(fd, 0)
				if exited {
					_ = unix.Close(fd)
					continue
				}
			}
			_ = unix.Close(fd)
			return err
		}
		targets = append(targets, fd)
	}
	for _, fd := range targets {
		if err := unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0); err != nil && !errors.Is(err, unix.ESRCH) {
			return err
		}
	}
	for _, fd := range targets {
		for {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				return errors.New("Resident is still live.")
			}
			exited, err := residentExited(fd, int((remaining+time.Millisecond-1)/time.Millisecond))
			if exited {
				break
			}
			if err != nil && !errors.Is(err, unix.EINTR) {
				return err
			}
		}
	}
	return nil
}

func verifyResident(pid int, root, session, start string) error {
	proc := filepath.Join("/proc", strconv.Itoa(pid))
	stat, err := os.ReadFile(filepath.Join(proc, "stat"))
	if err != nil {
		return err
	}
	text := string(stat)
	end := strings.LastIndex(text, ") ")
	if end < 0 {
		return errCleanupInput
	}
	fields := strings.Fields(text[end+2:])
	var metadata unix.Stat_t
	if err := unix.Stat(proc, &metadata); err != nil {
		return err
	}
	cwd, err := os.Readlink(filepath.Join(proc, "cwd"))
	if err != nil {
		return err
	}
	relative, err := filepath.Rel(root, cwd)
	if err != nil {
		return fmt.Errorf("compare resident root: %w", err)
	}
	if len(fields) <= 19 || fields[3] != session || fields[19] != start ||
		metadata.Uid != uint32(os.Geteuid()) || relative == ".." || strings.HasPrefix(relative, "../") {
		return errors.New("Resident identity no longer matches.")
	}
	return nil
}

func residentExited(fd, millis int) (bool, error) {
	poll := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	_, err := unix.Poll(poll, millis)
	return poll[0].Revents&(unix.POLLIN|unix.POLLHUP) != 0, err
}
