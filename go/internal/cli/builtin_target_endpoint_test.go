//go:build darwin || linux

package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

// A built-in pane target is resolved by looking at its supervisor's socket
// (native host/pty.rs socket_path_exists :468-474, reached from target.rs
// resolve's pane branch): a socket that is not there is no such pane, and
// any other failure of that look is HostError::Pty, "Built-in host: " and
// the io error's own text, through endpoint_failure: no suggestion. check
// and talk resolve the target here.
func TestBuiltInPaneTargetLookupErrorIsNativeHostError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a directory without search permission")
	}
	const pane = "pty_0123456789abcdef0123456789abcdef"
	root := home.Root{Dir: t.TempDir()}
	directory := filepath.Join(root.Dir, "pty")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	_, missing := application{}.resolveDirectPTYPane(t.Context(), root, pane, false)
	if missing == nil || missing.Code != "PANE_NOT_FOUND" || missing.Status != 3 {
		t.Fatalf("a socket that is not there = %+v, want PANE_NOT_FOUND", missing)
	}
	// The directory cannot be searched: the look fails with EACCES.
	if err := os.Chmod(directory, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(directory, 0o700) })
	_, failure := application{}.resolveDirectPTYPane(t.Context(), root, pane, false)
	if failure == nil || failure.Code != "RECONCILIATION_FAILED" || failure.Status != 1 || failure.Suggestion != "" ||
		failure.Message != "Built-in host: Permission denied (os error 13)" {
		t.Fatalf("a socket that cannot be looked at = %+v, want native's host error", failure)
	}
}
