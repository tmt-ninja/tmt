//go:build darwin || linux

package process

import (
	"os"
	"os/exec"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Replace replaces the caller with an explicitly selected executable.
func Replace(path string, args, env []string, input *os.File) error {
	return sys.ExecWithInput(path, args, env, input)
}

// ReplaceOnPath replaces the fixture caller using its declared executable search path.
func ReplaceOnPath(args, env []string, path string, input *os.File) error {
	return sys.ExecOnPathWithInput(args, env, path, input)
}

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
