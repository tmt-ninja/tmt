//go:build darwin || linux

package sys

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// OwnProcessGroup gives a new child a process group rooted at its own PID.
func OwnProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// OwnsProcessGroup reports whether this process is its group's leader.
func OwnsProcessGroup() bool {
	return syscall.Getpgrp() == os.Getpid()
}

// ForegroundExitStatus converts a reaped process to the shell's exit status.
func ForegroundExitStatus(state *os.ProcessState) (int, bool) {
	value, signaled, ok := ProcessExitStatus(state)
	if signaled {
		value += 128
	}
	return value, ok
}

// ProcessExitStatus reports the exit code or terminating signal separately.
func ProcessExitStatus(state *os.ProcessState) (value int, signaled, ok bool) {
	if state == nil {
		return 0, false, false
	}
	if code := state.ExitCode(); code >= 0 {
		return code, false, true
	}
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return int(status.Signal()), true, true
	}
	return 0, false, false
}

// WaitChild waits for a child without reaping it on context failure. This must
// be the sole waiter so the caller can safely signal the group before reaping.
func WaitChild(ctx context.Context, child *os.Process) (int, error) {
	status, err := waitChildStatus(ctx, child)
	if err != nil {
		return 0, err
	}
	return status.ExitStatus(), nil
}

// WaitChildResult preserves the difference between an exit code and a signal.
// It uses the same sole-reaper contract as WaitChild.
func WaitChildResult(ctx context.Context, child *os.Process) (value int, signaled bool, err error) {
	status, err := waitChildStatus(ctx, child)
	if err != nil {
		return 0, false, err
	}
	if status.Signaled() {
		return int(status.Signal()), true, nil
	}
	return status.ExitStatus(), false, nil
}

func waitChildStatus(ctx context.Context, child *os.Process) (syscall.WaitStatus, error) {
	var status syscall.WaitStatus
	const maxDelay = 25 * time.Millisecond
	delay := time.Millisecond
	var retry *time.Timer
	for {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		pid, err := syscall.Wait4(child.Pid, &status, syscall.WNOHANG, nil)
		if err != nil && !errors.Is(err, syscall.EINTR) {
			return 0, err
		}
		if pid == child.Pid {
			// Wait4 has consumed the wait status. Release Go's process handle.
			_ = child.Release()
			return status, nil
		}
		if retry == nil {
			retry = time.NewTimer(delay)
			defer retry.Stop()
		} else {
			retry.Reset(delay)
		}
		delay = min(2*delay, maxDelay)
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-retry.C:
		}
	}
}

// KillChildGroup signals the invocation-owned group while its leader is still
// unreaped, which pins the numeric group ID against reuse.
func KillChildGroup(pid int) error {
	err := syscall.Kill(-pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

// ChildGroupGone only inspects the numeric group. It is safe after reaping,
// when signaling the group would risk reaching a recycled ID.
func ChildGroupGone(pid int) bool {
	return errors.Is(syscall.Kill(-pid, 0), syscall.ESRCH)
}

// ChildExitedUnreaped reports that pid is this process's own child and has
// exited but was not reaped yet, so its number still names that child and its
// group. It reaps nothing; a child already reaped, by anyone, is false.
func ChildExitedUnreaped(pid int) bool {
	return pid > 0 && childExitedUnreaped(pid)
}

// TerminateChildGroup asks an invocation-owned group to stop (SIGTERM) while
// its leader is still unreaped (tmt-invoke Child::terminate_owned).
func TerminateChildGroup(pid int) error {
	return syscall.Kill(-pid, syscall.SIGTERM)
}
