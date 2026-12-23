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
)

type guardNamespace struct {
	root, marker string
	owned        bool
}

var privateGuard = sync.OnceValues(func() (guardNamespace, error) {
	if marker := os.Getenv(invoke.TmuxGuardEnv); marker != "" {
		if !filepath.IsAbs(marker) {
			return guardNamespace{}, errors.New("tmux test guard marker must be absolute")
		}
		return guardNamespace{root: filepath.Dir(marker), marker: marker}, nil
	}
	root, err := os.MkdirTemp("", "tmt-go-tmux-namespace-")
	if err != nil {
		return guardNamespace{}, err
	}
	// Record which process created this namespace, so a namespace left
	// behind by a process that never ran its guard's cleanup can be traced.
	_ = os.WriteFile(filepath.Join(root, "creator"), []byte(fmt.Sprintf("%s pid=%d ppid=%d\n", os.Args[0], os.Getpid(), os.Getppid())), 0o600)
	marker := filepath.Join(root, "host-refusals")
	dirs := []string{filepath.Dir(HostDefaultSocket()), "/tmp/tmux-" + strconv.Itoa(os.Getuid())}
	if socket, _, _ := strings.Cut(os.Getenv("TMUX"), ","); filepath.IsAbs(socket) {
		dirs = append(dirs, filepath.Dir(socket))
	}
	if err := invoke.InitTmuxGuard(marker, dirs); err != nil {
		_ = os.RemoveAll(root)
		return guardNamespace{}, err
	}
	return guardNamespace{root: root, marker: marker, owned: true}, nil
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
	return func() error {
		err := invoke.CheckTmuxGuardMarker(guard.marker)
		if guard.owned {
			err = errors.Join(err, os.RemoveAll(guard.root))
		}
		return errors.Join(err, providerblock.Cleanup())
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
