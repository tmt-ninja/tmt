package tmux

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestTmuxGuardUnsetPreservesTheExactSpawn(t *testing.T) {
	t.Setenv(invoke.TmuxGuardEnv, "")
	if err := os.Unsetenv(invoke.TmuxGuardEnv); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX", "/outside/socket,12,0")
	t.Setenv("TMUX_PANE", "%99")
	const socket = "/tmp/tmux-fixture/native"
	input := []byte{'A', '\n', 0, 'B'}
	env := make([]string, 0)
	for _, value := range os.Environ() {
		if !strings.HasPrefix(value, "TMUX=") && !strings.HasPrefix(value, "TMUX_PANE=") {
			env = append(env, value)
		}
	}
	want := ports.ProcessSpec{Path: "/fixture/tmux", Args: []string{"-u", "-S", socket, "load-buffer", "-b", "buf", "-"},
		Env: env, Stdin: input, Timeout: operationTimeout, MaxOut: 123}
	calls := 0
	c := Client{Path: want.Path, Process: runFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		calls++
		if !reflect.DeepEqual(spec, want) {
			t.Fatal("unset guard changed the native process spec")
		}
		return ports.Bounded{Stdout: []byte("exact\x00bytes")}, nil
	})}
	if result, err := c.run(t.Context(), socket, 123, input, "load-buffer", "-b", "buf", "-"); calls != 1 || result != "exact\x00bytes" || err != nil {
		t.Fatalf("native run = %q, %v, calls %d", result, err, calls)
	}
}

func TestTmuxGuardRefusalNeverReachesProcessRunner(t *testing.T) {
	root := t.TempDir()
	marker := filepath.Join(root, "marker")
	host := filepath.Join(root, "host")
	if err := invoke.InitTmuxGuard(marker, []string{host}); err != nil {
		t.Fatal(err)
	}
	t.Setenv(invoke.TmuxGuardEnv, marker)
	c := Client{Path: "/fixture/tmux", Process: runFunc(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
		t.Fatal("guard attempted a host tmux spawn")
		return ports.Bounded{}, nil
	})}
	if _, err := c.run(t.Context(), filepath.Join(host, "named"), 123, nil, "list-panes"); !errors.Is(err, invoke.ErrTestHostTmux) {
		t.Fatalf("host spawn = %v", err)
	}
	if err := invoke.CheckTmuxGuardMarker(marker); !errors.Is(err, invoke.ErrTestHostTmux) {
		t.Fatalf("suite could not detect the refused attempt: %v", err)
	}
}
