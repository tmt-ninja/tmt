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

// QuitSignal asks a process to end with its stacks.
const QuitSignal = syscall.SIGQUIT

// ContinueSignal reaches a process group that the shell resumes with fg or bg.
const ContinueSignal = syscall.SIGCONT

// StopSignals end a foreground loop after its joined cleanup (native
// signal_hook registration of INT, TERM and HUP).
func StopSignals() []os.Signal { return []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} }

// ProcessGone reports only conclusive kernel evidence that a positive PID is absent.
func ProcessGone(pid int) bool {
	return pid > 0 && errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

// TerminateProcess sends one TERM to a single process using its handle when available.
func TerminateProcess(process *os.Process) error {
	return process.Signal(syscall.SIGTERM)
}
