package tmuxtest

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
	"github.com/tmt-ninja/tmt/go/test/testend"
)

type guardNamespace struct {
	root, marker string
	run          *testend.Run // nil in a re-executed child, whose parent owns it
}

var privateGuard = sync.OnceValues(func() (guardNamespace, error) {
	if marker := os.Getenv(invoke.TmuxGuardEnv); marker != "" {
		if !filepath.IsAbs(marker) {
			return guardNamespace{}, errors.New("tmux test guard marker must be absolute")
		}
		return guardNamespace{root: filepath.Dir(marker), marker: marker}, nil
	}
	const name = "host-refusals"
	run, err := testend.Begin(invoke.TmuxGuardEnv, name)
	if err != nil {
		return guardNamespace{}, err
	}
	root, marker := run.Folder, filepath.Join(run.Folder, name)
	dirs := []string{filepath.Dir(HostDefaultSocket()), "/tmp/tmux-" + strconv.Itoa(os.Getuid())}
	if socket, _, _ := strings.Cut(os.Getenv("TMUX"), ","); filepath.IsAbs(socket) {
		dirs = append(dirs, filepath.Dir(socket))
	}
	if err := invoke.InitTmuxGuard(marker, dirs); err != nil {
		_, endErr := run.End()
		return guardNamespace{}, errors.Join(err, endErr)
	}
	return guardNamespace{root: root, marker: marker, run: run}, nil
})

// GuardEnv returns the fields to include in a child environment built from
// scratch: the tmux guard, and the test process's own private state folder, so
// that Core in process and its children see the same approvals. It leaves the
// real tmux executable and PATH alone.
func GuardEnv() []string {
	guard, err := privateGuard()
	if err != nil {
		panic("tmuxtest: private tmux guard: " + err.Error())
	}
	env := []string{"TMUX_TMPDIR=" + guard.root, invoke.TmuxGuardEnv + "=" + guard.marker}
	if state := os.Getenv("XDG_STATE_HOME"); state != "" {
		env = append(env, "XDG_STATE_HOME="+state)
	}
	return env
}

// BeginGuard arms the test process and returns a final check and cleanup.
// A re-executed test process shares its parent's marker and never removes it.
func dropHostPane(marker string) error {
	// No test uses an inherited Rex pane; one would reach the person's server.
	for _, name := range []string{"REX_SERVER", "REX_BLOCK", "REX_SESSION", "REX_CLIENT", "REX_CONFIG"} {
		if err := os.Unsetenv(name); err != nil {
			return err
		}
	}
	socket, _, _ := strings.Cut(os.Getenv("TMUX"), ",")
	host := socket == ""
	if !host {
		var err error
		if host, err = invoke.IsTmuxTestHostSocket(marker, socket); err != nil {
			return err
		}
	}
	if !host {
		return nil
	}
	return errors.Join(os.Unsetenv("TMUX"), os.Unsetenv("TMUX_PANE"))
}

func BeginGuard() (func() error, error) {
	guard, err := privateGuard()
	if err != nil {
		return nil, err
	}
	// privateGuard has recorded the inherited TMUX socket directory as a host
	// directory. An agent's TMUX and TMUX_PANE naming that host server are
	// dropped, so in-process caller probes cannot even look at it, whether or
	// not the suite was started under env -u TMUX -u TMUX_PANE. A re-executed
	// worker inside a private test pane keeps its private TMUX.
	if err := dropHostPane(guard.marker); err != nil {
		return nil, err
	}
	if err := errors.Join(os.Setenv("TMUX_TMPDIR", guard.root), os.Setenv(invoke.TmuxGuardEnv, guard.marker)); err != nil {
		return nil, err
	}
	if guard.run != nil {
		// Every temporary folder of the run lies in its own.
		if err := os.Setenv("TMPDIR", guard.root); err != nil {
			return nil, err
		}
	}
	return func() error {
		err := errors.Join(invoke.CheckTmuxGuardMarker(guard.marker), providerblock.Cleanup())
		if guard.run == nil {
			return err
		}
		left, endErr := guard.run.End()
		if left != "" {
			fmt.Fprintf(os.Stderr, "ended what the tests had left running:\n%s", left)
		}
		return errors.Join(err, endErr)
	}, nil
}

// RunGuarded is the TestMain entry for packages without other suite cleanup.
func RunGuarded(m *testing.M) int {
	finish, err := BeginGuard()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	status := m.Run()
	if err := finish(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return status
}

// CheckCommand covers the Go harness's raw tmux launches outside the adapter:
// Server.cmd (start, fixture calls, cleanup) and the native client started
// through script(1) by internal/adapters/tmux/focus_test.go and
// internal/cli/focus_test.go. Use GuardEnv for an env built from scratch.
// The native TypeScript harness has its own private tmux wrapper.
func CheckCommand(args, env []string) error { return invoke.CheckTmuxTestSocket(args, env) }
