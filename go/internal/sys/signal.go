//go:build darwin || linux

package sys

import (
	"errors"
	"os"
	"syscall"
)

// TerminationSignal requests orderly process termination on Unix.
const TerminationSignal = syscall.SIGTERM

// HangupSignal reports a closed controlling terminal on Unix.
const HangupSignal = syscall.SIGHUP

// KillSignal ends a process that ignored TERM (native explicit stop's KILL).
const KillSignal = syscall.SIGKILL

// ProcessGone reports only conclusive kernel evidence that a positive PID is absent.
func ProcessGone(pid int) bool {
	return pid > 0 && errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

// TerminateProcess sends one TERM to a single process using its handle when available.
func TerminateProcess(process *os.Process) error {
	return process.Signal(syscall.SIGTERM)
}

// SuspendSignal is the terminal's job-control stop signal.
const SuspendSignal = syscall.SIGTSTP
