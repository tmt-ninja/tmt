package testend

import (
	"encoding/binary"
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

func programs() ([]program, error) {
	infos, err := unix.SysctlKinfoProcSlice("kern.proc.uid", os.Geteuid())
	if err != nil {
		return nil, err
	}
	all := make([]program, 0, len(infos))
	for i := range infos {
		all = append(all, read(&infos[i]))
	}
	return all, nil
}

func look(pid int) (program, error) {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return program{}, err
	}
	return read(info), nil
}

func read(info *unix.KinfoProc) program {
	start := info.Proc.P_starttime
	return program{pid: int(info.Proc.P_pid), parent: int(info.Eproc.Ppid),
		start: fmt.Sprintf("%d.%06d", start.Sec, start.Usec), gone: info.Proc.P_stat == 5}
}

// words reads KERN_PROCARGS2: the number of arguments, the file, padding, the
// arguments and the environment. macOS leaves the last out for its own programs.
func words(pid int) (argv, env []string) {
	raw, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil || len(raw) < 4 {
		return nil, nil
	}
	count := int(binary.NativeEndian.Uint32(raw))
	_, rest, found := strings.Cut(string(raw[4:]), "\x00")
	if !found {
		return nil, nil
	}
	all := strings.Split(strings.TrimLeft(rest, "\x00"), "\x00")
	count = min(max(count, 0), len(all))
	return all[:count], all[count:]
}
