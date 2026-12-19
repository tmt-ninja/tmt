//go:build darwin || linux

package process

import (
	"os"
	"os/exec"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// ReplaceOnPath replaces the fixture caller using its declared executable search path.
func ReplaceOnPath(args, env []string, path string, input *os.File) error {
	return sys.ExecOnPathWithInput(args, env, path, input)
}

// ReplaceWithExecutable replaces this process and preserves the terminal,
// standard streams and exit status of the invoked executable.
func ReplaceWithExecutable(path string, args, env []string) error {
	if !filepath.IsAbs(path) {
		return ErrChildNotStarted
	}
	return sys.Exec(path, append([]string{path}, args...), env)
}

// NativeFileErrorText displays a Unix I/O error as Rust's std::io::Error does.
func NativeFileErrorText(err error) string { return sys.NativeFileErrorText(err) }

// OtherReaderPID identifies a concurrent reader without changing its record lock.
func OtherReaderPID(file *os.File) (int, error) { return sys.OtherReaderPID(file) }

// OwnProcessGroup configures a child to lead a new group in the same session.
func OwnProcessGroup(cmd *exec.Cmd) {
	sys.OwnProcessGroup(cmd)
}

// ExitStatus preserves either an exit code or a signal number after reaping.
func ExitStatus(state *os.ProcessState) (value int, signaled, ok bool) {
	return sys.ProcessExitStatus(state)
}

// SignalName returns the platform name for a terminating signal.
func SignalName(number int) string {
	return sys.SignalName(number)
}

// ErrorNumber reports the wrapped platform failure, if present.
func ErrorNumber(err error) (number int, name string, ok bool) {
	return sys.ErrorNumber(err)
}
