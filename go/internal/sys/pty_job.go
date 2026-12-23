//go:build darwin || linux

package sys

import (
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

type PTYWaitKind uint8

const (
	PTYRunning PTYWaitKind = iota
	PTYStopped
	PTYContinued
	PTYExited
	PTYSignaled
)

type PTYWaitStatus struct {
	Kind  PTYWaitKind
	Value int
}

// PollPTYChild is the exclusive waiter for a supervised child. It retains the
// child's PID while the child is stopped or running and releases the original
// process handle only after consuming its terminal status.
func PollPTYChild(child *os.Process) (PTYWaitStatus, error) {
	for {
		var status syscall.WaitStatus
		pid, err := syscall.Wait4(child.Pid, &status, syscall.WNOHANG|syscall.WUNTRACED|syscall.WCONTINUED, nil)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil || pid == 0 {
			return PTYWaitStatus{}, err
		}
		switch {
		case ptyWaitContinued(status):
			return PTYWaitStatus{Kind: PTYContinued}, nil
		case status&0x7f == 0x7f:
			return PTYWaitStatus{Kind: PTYStopped}, nil
		case status.Exited():
			_ = child.Release()
			return PTYWaitStatus{Kind: PTYExited, Value: status.ExitStatus()}, nil
		case status.Signaled():
			_ = child.Release()
			return PTYWaitStatus{Kind: PTYSignaled, Value: int(status.Signal())}, nil
		}
	}
}

// PTYForegroundGroup observes the foreground group on the owned master.
func PTYForegroundGroup(master *os.File) (int, error) {
	var group int
	err := controlFile(master, func(fd int) error {
		var err error
		for {
			group, err = unix.IoctlGetInt(fd, unix.TIOCGPGRP)
			if !errors.Is(err, unix.EINTR) {
				return err
			}
		}
	})
	return group, err
}

// TerminalForeground verifies the selected process group on a native tty.
// The slave of another session can require a process-table cross-check.
func TerminalForeground(tty string, pid int) bool {
	if pid <= 0 || !strings.HasPrefix(tty, "/dev/") || strings.Contains(tty, "/../") {
		return false
	}
	file, err := OpenReadOnlyNoFollow(tty)
	if err != nil {
		return false
	}
	defer file.Close()
	group, err := unix.Getpgid(pid)
	if err != nil || group <= 0 {
		return false
	}
	if active, err := PTYForegroundGroup(file); err == nil && active == group {
		return true
	}
	var stat unix.Stat_t
	if err := controlFile(file, func(fd int) error { return unix.Fstat(fd, &stat) }); err != nil ||
		stat.Mode&unix.S_IFMT != unix.S_IFCHR {
		return false
	}
	return processTerminalForeground(pid, uint64(stat.Rdev))
}

type PTYSignal uint8

const (
	PTYContinue PTYSignal = iota
	PTYHangup
	PTYKill
)

// SignalPTYChildGroups is called only by the sole waiter while the launcher
// remains unreaped. Only the launcher's group and the owned terminal's
// foreground group in that same session may receive a signal.
func SignalPTYChildGroups(master *os.File, launcher int, request PTYSignal) error {
	if launcher <= 0 || request > PTYKill {
		return os.ErrInvalid
	}
	signal := [...]unix.Signal{unix.SIGCONT, unix.SIGHUP, unix.SIGKILL}[request]
	var foregroundErr error
	foreground, err := PTYForegroundGroup(master)
	if err == nil && foreground > 0 && foreground != launcher {
		if session, err := unix.Getsid(foreground); err == nil && session == launcher {
			if again, err := PTYForegroundGroup(master); err == nil && again == foreground {
				foregroundErr = unix.Kill(-foreground, signal)
			}
		}
	}
	return errors.Join(foregroundErr, unix.Kill(-launcher, signal))
}

// PTYLeadsForeground reports whether pid's process group holds the
// foreground of the terminal behind master (native supervisor.rs stop_key:
// getpgid against tcgetpgrp).
func PTYLeadsForeground(master *os.File, pid int) bool {
	if pid <= 0 {
		return false
	}
	group, err := unix.Getpgid(pid)
	if err != nil || group <= 0 {
		return false
	}
	active, err := PTYForegroundGroup(master)
	return err == nil && active == group
}

// StartInForeground starts cmd in a process group of its own and makes that
// the terminal's foreground, as a shell does with a job. The caller must lead
// the terminal's session. A program can then suspend itself: the kernel drops
// that request for a group that has no parent in its session. release gives
// the terminal back to the caller once the child has ended. Without such a
// terminal, cmd starts in the caller's group.
func StartInForeground(cmd *exec.Cmd, tty *os.File) (release func(), err error) {
	own := unix.Getpgrp()
	if group, err := PTYForegroundGroup(tty); err != nil || group != own || own != os.Getpid() {
		return func() {}, cmd.Start()
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return func() {}, err
	}
	// A child that already used the terminal was stopped for it. Continue it.
	pid := cmd.Process.Pid
	if err := setForeground(tty, pid); err == nil {
		_ = unix.Kill(-pid, unix.SIGCONT)
	}
	return func() {
		// From the background this change raises SIGTTOU, which would stop us.
		signal.Ignore(unix.SIGTTOU)
		defer signal.Reset(unix.SIGTTOU)
		_ = setForeground(tty, own)
	}, nil
}

func setForeground(tty *os.File, group int) error {
	return controlFile(tty, func(fd int) error {
		return unix.IoctlSetPointerInt(fd, unix.TIOCSPGRP, group)
	})
}
