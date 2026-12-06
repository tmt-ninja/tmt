package sys

import (
	"errors"

	"golang.org/x/sys/unix"
)

func processCommName(pid int) (string, ArgsStatus) {
	argv, status := ProcessArgv(pid)
	if status != ArgsRead {
		return "", status
	}
	return argv[0], ArgsRead
}

func readProcessArgv(pid int) ([]string, ArgsStatus) {
	raw, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		// macOS answers EINVAL both for a zombie and for another user's
		// process; a signal probe tells another user's live process (EPERM)
		// from one that is gone.
		if errors.Is(err, unix.ESRCH) {
			return nil, ArgsGone
		}
		if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
			switch probe := unix.Kill(pid, 0); {
			case probe == nil:
				if start, ok := readProcessStart(pid); ok && start.State == 'Z' {
					return nil, ArgsGone
				}
				return nil, ArgsUnreadable
			case errors.Is(probe, unix.EPERM):
				return nil, ArgsDenied
			case errors.Is(probe, unix.ESRCH):
				return nil, ArgsGone
			}
		}
		return nil, ArgsUnreadable
	}
	if len(raw) > ArgsLimit {
		return nil, ArgsUnreadable
	}
	argv, ok := parseProcargs2(raw)
	if !ok {
		return nil, ArgsUnreadable
	}
	return argv, ArgsRead
}
