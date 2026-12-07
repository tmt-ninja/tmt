package tmux

import (
	"context"
	"errors"
	"fmt"
	"io/fs"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
)

// CommandDiagnostic is native TmuxError's Display for a tmux command that
// failed to run, to complete or to exit cleanly (tmt-adapters tmux/mod.rs
// :228-266): the operation sentence, one classified cause, and whether the
// child's cleanup failed. It answers false for an error that is not a tmux
// command failure. A denied socket has its own sentence and code; callers
// take that case out first.
//
// The cause is the first that applies, in native's order: a spent deadline,
// output over its bound, a spawn errno, tmux's exit status, the signal that
// ended it.
func CommandDiagnostic(err error) (string, bool) {
	if !IsCommandFailure(err) {
		return "", false
	}
	text := "Could not execute tmux operation"
	var exit *commandExit
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		text += " (ETIMEDOUT)"
	case errors.Is(err, process.ErrOutputLimit):
		text += " (ENOBUFS)"
	case process.ExecPermissionErrno(err) != "":
		// EACCES or EPERM, by its exact cause.
		text += " (" + process.ExecPermissionErrno(err) + ")"
	case errors.Is(err, fs.ErrNotExist):
		text += " (ENOENT)"
	case errors.As(err, &exit) && exit.status >= 1 && exit.status <= 255:
		text += fmt.Sprintf(" (tmux exit %d)", exit.status)
	case errors.As(err, &exit) && exit.signal == 9:
		text += " (SIGKILL)"
	case errors.As(err, &exit) && exit.signal == 15:
		text += " (SIGTERM)"
	}
	if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
		text += " (cleanup failed)"
	}
	return text + ".", true
}
