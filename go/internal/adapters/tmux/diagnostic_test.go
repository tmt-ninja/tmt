package tmux

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
)

// Each row is one arm of native TmuxError's Display (tmt-adapters
// tmux/mod.rs :228-266), with the line that writes it.
func TestCommandDiagnosticIsNativeDisplay(t *testing.T) {
	failed := func(err error) error { return &commandFailure{fmt.Errorf("tmux list-panes: %w", err)} }
	locked := filepath.Join(t.TempDir(), "locked")
	if err := os.Mkdir(locked, 0); err != nil {
		t.Fatal(err)
	}
	_, denied := os.Stat(filepath.Join(locked, "tmux"))
	_, missing := os.Stat(filepath.Join(t.TempDir(), "tmux"))
	if denied == nil || missing == nil {
		t.Fatal("the fixture paths answered")
	}
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		// :234 CommandFailure::Timeout.
		{"deadline", failed(context.DeadlineExceeded), "Could not execute tmux operation (ETIMEDOUT)."},
		// :235 CommandFailure::OutputLimit.
		{"output limit", failed(process.ErrOutputLimit), "Could not execute tmux operation (ENOBUFS)."},
		// :237-239 the spawn errnos, from real errors. EPERM takes the same
		// arm as EACCES through process.ExecPermissionErrno, which has its
		// own unit; nothing here can raise it.
		{"EACCES", failed(denied), "Could not execute tmux operation (EACCES)."},
		{"ENOENT", failed(missing), "Could not execute tmux operation (ENOENT)."},
		// :245-250 an exit status of 1..255.
		{"exit status", &commandExit{op: "list-panes", status: 1}, "Could not execute tmux operation (tmux exit 1)."},
		{"highest exit status", &commandExit{op: "list-panes", status: 255}, "Could not execute tmux operation (tmux exit 255)."},
		// :251-260 the two named signals; any other signal adds nothing.
		{"SIGKILL", &commandExit{op: "list-panes", status: -1, signal: 9}, "Could not execute tmux operation (SIGKILL)."},
		{"SIGTERM", &commandExit{op: "list-panes", status: -1, signal: 15}, "Could not execute tmux operation (SIGTERM)."},
		{"another signal", &commandExit{op: "list-panes", status: -1, signal: 1}, "Could not execute tmux operation."},
		// No classified cause.
		{"other failure", failed(errors.New("wait failed")), "Could not execute tmux operation."},
		// :262-264 the cleanup suffix follows the cause.
		{"deadline and cleanup", failed(errors.Join(context.DeadlineExceeded, process.ErrChildCleanupUnconfirmed)),
			"Could not execute tmux operation (ETIMEDOUT) (cleanup failed)."},
		{"cleanup alone", failed(process.ErrChildCleanupUnconfirmed), "Could not execute tmux operation (cleanup failed)."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, ok := CommandDiagnostic(tc.err); !ok || got != tc.want {
				t.Fatalf("diagnostic = %q, %t; want %q", got, ok, tc.want)
			}
		})
	}
	if text, ok := CommandDiagnostic(errors.New("invalid tmux pane ID")); ok || text != "" {
		t.Fatalf("a refusal that is not a command failure was classified: %q", text)
	}
}
