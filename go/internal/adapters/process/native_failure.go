package process

import (
	"context"
	"errors"
	"fmt"

	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// CommandFailure carries native process.rs CommandError's Display for a
// bounded child: "External command failed: <kind>", with " (cleanup failed)"
// when the child's cleanup was not confirmed. Kind is CommandFailure's Debug
// form. Neither argv nor child output is part of it.
type CommandFailure struct {
	Kind    string
	Cleanup bool
	cause   error
}

func (f *CommandFailure) Error() string {
	text := "External command failed: " + f.Kind
	if f.Cleanup {
		text += " (cleanup failed)"
	}
	return text
}

func (f *CommandFailure) Unwrap() error { return f.cause }

// RunFailure is the native form of an error Runner.Run returned, or nil for
// an error that is not the runner's own (a cancelled caller, a refused spec).
func RunFailure(err error) *CommandFailure {
	var kind string
	switch {
	case err == nil || errors.Is(err, context.Canceled):
		return nil
	case errors.Is(err, ErrChildNotStarted):
		kind = "Spawn"
	case errors.Is(err, context.DeadlineExceeded):
		kind = "Timeout"
	case errors.Is(err, ErrOutputLimit):
		kind = "OutputLimit"
	case errors.Is(err, ErrChildCleanupUnconfirmed):
		kind = "Io"
	default:
		return nil
	}
	return &CommandFailure{Kind: kind, Cleanup: errors.Is(err, ErrChildCleanupUnconfirmed), cause: err}
}

// ExitFailure is the native form of a finished child's status: a signal exit
// has no code.
func ExitFailure(out ports.Bounded) *CommandFailure {
	if out.Signal != 0 {
		return &CommandFailure{Kind: fmt.Sprintf("Exit { code: None, signal: Some(%d) }", out.Signal)}
	}
	return &CommandFailure{Kind: fmt.Sprintf("Exit { code: Some(%d), signal: None }", out.ExitCode)}
}
