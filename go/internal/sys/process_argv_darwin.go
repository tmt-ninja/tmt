package sys

import (
	"errors"
	"os"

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
	argv, _, status := readProcargs2(pid)
	return argv, status
}

func readProcessEnvironment(pid int) ([]byte, ArgsStatus) {
	_, environment, status := readProcargs2(pid)
	return environment, status
}

func readProcargs2(pid int) ([]string, []byte, ArgsStatus) {
	raw, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		// macOS answers EINVAL both for a zombie and for another user's
		// process; a signal probe alone cannot distinguish a setuid
		// parent from an unreadable process owned by the caller.
		if errors.Is(err, unix.ESRCH) {
			return nil, nil, ArgsGone
		}
		if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
			switch probe := unix.Kill(pid, 0); {
			case probe == nil:
				info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
				if err != nil {
					return nil, nil, ArgsUnreadable
				}
				start, ok := darwinProcessStart(pid, info)
				if !ok {
					return nil, nil, ArgsUnreadable
				}
				return nil, nil, procargs2Failure(start.State, info.Eproc.Pcred.P_ruid, info.Eproc.Ucred.Uid, uint32(os.Geteuid()))
			case errors.Is(probe, unix.EPERM):
				return nil, nil, ArgsDenied
			case errors.Is(probe, unix.ESRCH):
				return nil, nil, ArgsGone
			}
		}
		return nil, nil, ArgsUnreadable
	}
	if len(raw) > ArgsLimit {
		return nil, nil, ArgsUnreadable
	}
	argv, environment, ok := parseProcargs2(raw)
	if !ok {
		return nil, nil, ArgsUnreadable
	}
	return argv, environment, ArgsRead
}
