//go:build darwin || linux

package sys

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"golang.org/x/sys/unix"
)

// OpenPTY opens a private Unix pseudo-terminal. The master supports bounded
// reads and writes, while the slave is suitable for a foreground child.
func OpenPTY(cols, rows uint16) (master, slave *os.File, err error) {
	if cols == 0 || rows == 0 {
		return nil, nil, os.ErrInvalid
	}
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("open PTY master: %w", err)
	}
	master = os.NewFile(uintptr(fd), "/dev/ptmx")
	slaveFD, name, err := openPTYSlave(fd)
	if err != nil {
		return nil, nil, errors.Join(fmt.Errorf("open PTY slave: %w", err), master.Close())
	}
	slave = os.NewFile(uintptr(slaveFD), name)
	if err := ResizePTY(master, cols, rows); err != nil {
		return nil, nil, errors.Join(fmt.Errorf("set PTY size: %w", err), slave.Close(), master.Close())
	}
	return master, slave, nil
}

// ResizePTY sets the terminal size without changing the master’s descriptor
// flags or taking it out of Go's poller.
func ResizePTY(terminal *os.File, cols, rows uint16) error {
	if cols == 0 || rows == 0 {
		return os.ErrInvalid
	}
	raw, err := terminal.SyscallConn()
	if err != nil {
		return err
	}
	var resizeErr error
	err = raw.Control(func(fd uintptr) {
		resizeErr = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, &unix.Winsize{Col: cols, Row: rows})
	})
	return errors.Join(err, resizeErr)
}

// ReadAvailablePTY drains queued bytes from the nonblocking master without
// waiting for a descendant that still holds the slave. The caller is its sole reader.
func ReadAvailablePTY(terminal *os.File, buffer []byte) (int, error) {
	var n int
	err := controlFile(terminal, func(fd int) error {
		var err error
		for {
			n, err = unix.Read(fd, buffer)
			if !errors.Is(err, unix.EINTR) {
				break
			}
		}
		if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EWOULDBLOCK) {
			n = 0
			return nil
		}
		return err
	})
	return n, err
}

// CommandOnPTY configures an unstarted command to own a fresh session and use
// the slave descriptor as its controlling terminal and all three streams.
func CommandOnPTY(command *exec.Cmd, slave *os.File) {
	command.Stdin, command.Stdout, command.Stderr = slave, slave, slave
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
}

// StartOnPTY starts the command as the first process of a new terminal. A
// program inherits the signals that its parent ignores, and a shell ignores
// Ctrl-C for what it runs in the background. A terminal started from there
// must not pass that on, or its keys would stop nothing, for as long as it lives.
func StartOnPTY(command *exec.Cmd, slave *os.File) error {
	CommandOnPTY(command, slave)
	for _, key := range []os.Signal{unix.SIGINT, unix.SIGQUIT, unix.SIGHUP, unix.SIGTSTP, unix.SIGTTIN, unix.SIGTTOU} {
		if signal.Ignored(key) {
			// A caught signal gets its default action in the new process.
			signal.Notify(make(chan os.Signal, 1), key)
			defer signal.Ignore(key)
		}
	}
	return command.Start()
}
