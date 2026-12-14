//go:build darwin || linux

package sys

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// ExecWithInput replaces fd 0 before replacing the current process image.
// The caller must own the invocation and must never resume ordinary work
// after a failed replacement.
func ExecWithInput(path string, args, env []string, input *os.File) error {
	if err := replaceStdin(input); err != nil {
		return err
	}
	return Exec(path, args, env)
}

// ExecOnPathWithInput searches the declared PATH via exec so denied candidates
// remain distinguishable from missing ones. A name with a slash bypasses PATH.
func ExecOnPathWithInput(args, env []string, path string, input *os.File) error {
	name := args[0]
	if strings.ContainsRune(name, '/') {
		return ExecWithInput(name, args, env, input)
	}
	if err := replaceStdin(input); err != nil {
		return err
	}
	result := syscall.ENOENT
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			dir = "."
		}
		switch err := Exec(dir+"/"+name, args, env); err {
		case syscall.EACCES:
			result = syscall.EACCES
		case syscall.ENOENT, syscall.ENOTDIR:
		default:
			return err
		}
	}
	return result
}

func replaceStdin(input *os.File) error {
	if input == nil {
		return nil
	}
	return unix.Dup2(int(input.Fd()), 0)
}

// SignalName returns the OS name for a terminating signal.
func SignalName(number int) string {
	return unix.SignalName(syscall.Signal(number))
}

// ErrorNumber reports the OS failure retained in a wrapped error.
func ErrorNumber(err error) (number int, name string, ok bool) {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return 0, "", false
	}
	return int(errno), unix.ErrnoName(errno), true
}

// TakeStdin duplicates an inherited handle close-on-exec and replaces stdin
// with the null device, so later children cannot prolong the handle's life.
func TakeStdin() (*os.File, error) {
	null, err := os.Open(os.DevNull)
	if err != nil {
		return nil, err
	}
	defer null.Close()
	fd, err := unix.FcntlInt(0, unix.F_DUPFD_CLOEXEC, 3)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), "inherited stdin")
	if err = replaceStdin(null); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}
