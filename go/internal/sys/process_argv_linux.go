package sys

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"strconv"
)

func processCommName(pid int) (string, ArgsStatus) {
	if pid <= 0 {
		return "", ArgsGone
	}
	name := ProcessName(pid)
	if name == "" {
		return "", ArgsUnreadable
	}
	return name, ArgsRead
}

func readProcessArgv(pid int) ([]string, ArgsStatus) {
	raw, status := readProcessFile(pid, "cmdline")
	if status != ArgsRead {
		return nil, status
	}
	argv, ok := parseCmdline(raw)
	if !ok {
		return nil, ArgsUnreadable
	}
	return argv, ArgsRead
}

func readProcessEnvironment(pid int) ([]byte, ArgsStatus) {
	raw, status := readProcessFile(pid, "environ")
	if status == ArgsRead && len(raw) > ArgsLimit {
		return nil, ArgsUnreadable
	}
	return raw, status
}

func readProcessFile(pid int, name string) ([]byte, ArgsStatus) {
	file, err := os.Open("/proc/" + strconv.Itoa(pid) + "/" + name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, ArgsGone
	case errors.Is(err, fs.ErrPermission):
		return nil, ArgsDenied
	case err != nil:
		return nil, ArgsUnreadable
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, ArgsLimit+1))
	if err != nil {
		return nil, ArgsUnreadable
	}
	return raw, ArgsRead
}
