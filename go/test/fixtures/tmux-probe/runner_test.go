package main

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/ports"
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
