package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func TestRunnerRefusesAForeignSocketBeforeSpawn(t *testing.T) {
	root := filepath.Join(t.TempDir(), "te2e-private")
	socket := filepath.Join(root, "tmux-"+strconv.Itoa(os.Getuid()), "tmt-e2e-session")
	runner := &observedRunner{root: root, socket: socket, tmuxPath: "/must/not/spawn/tmux"}
	_, err := runner.Run(t.Context(), ports.ProcessSpec{
		Path: runner.tmuxPath, Args: []string{"-S", "/tmp/foreign/tmux.sock", "list-panes"},
	})
	if err == nil || runner.count != 0 {
		t.Fatalf("foreign socket: count %d, error %v", runner.count, err)
	}
}

// Refuse both inventory and loss probes without contacting a server.
type unavailableServer struct{ calls []string }

func (s *unavailableServer) Run(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	for _, arg := range spec.Args {
		if arg == "list-panes" || arg == "display-message" {
			s.calls = append(s.calls, arg)
			break
		}
	}
	return ports.Bounded{ExitCode: 1}, nil
}

func TestForeignProbeRequiresSocketAndProcessLoss(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, "/usr/bin/true")
	child.Env = []string{"HOME=" + dir, "TMT_HOME=" + dir + "/tmt", "TMT_GO_HOME=" + dir + "/go", "PATH=" + clitest.ToolPath, "XDG_CONFIG_HOME=" + dir + "/config"}
	if err := clitest.Run(child); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "missing.sock")
	check := func(pid int, want string) {
		t.Helper()
		server := &unavailableServer{}
		got, err := probe(ctx, tmux.Client{Path: "/must/not/spawn/tmux", Process: server}, socket, uint64(pid), nil, false)
		if err != nil || got["status"] != want || !slices.Equal(server.calls, []string{"list-panes", "display-message"}) {
			t.Fatalf("want %s after discovery and loss probe, got %v, %v, calls %v", want, got, err, server.calls)
		}
	}
	check(os.Getpid(), "unknown")
	check(child.Process.Pid, "dead")
	if err := os.WriteFile(socket, nil, 0600); err != nil {
		t.Fatal(err)
	}
	check(child.Process.Pid, "unknown")
}
