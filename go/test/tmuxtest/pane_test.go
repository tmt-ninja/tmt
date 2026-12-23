package tmuxtest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

func TestCheckPaneRefusesAPaneThatCouldReachTheHost(t *testing.T) {
	guard, dir := os.Getenv(invoke.TmuxGuardEnv), os.Getenv("TMUX_TMPDIR")
	private := filepath.Join(t.TempDir(), "s")
	hostDir := filepath.Dir(filepath.Dir(HostDefaultSocket()))
	for i, test := range []struct {
		name, socket string
		env          []string
		ok           bool
	}{
		{"guarded", "", []string{invoke.TmuxGuardEnv + "=" + guard, "TMUX_TMPDIR=" + dir}, true},
		{"private tmux", private, []string{invoke.TmuxGuardEnv + "=" + guard, "TMUX_TMPDIR=" + dir, "TMUX=" + private + ",1,0", "TMUX_PANE=%0"}, true},
		{"built from scratch", "", nil, false},
		{"no private directory", "", []string{invoke.TmuxGuardEnv + "=" + guard}, false},
		{"host directory", "", []string{invoke.TmuxGuardEnv + "=" + guard, "TMUX_TMPDIR=" + hostDir}, false},
		{"inherited pane", "", []string{invoke.TmuxGuardEnv + "=" + guard, "TMUX_TMPDIR=" + dir, "TMUX_PANE=%3"}, false},
		{"another server", private, []string{invoke.TmuxGuardEnv + "=" + guard, "TMUX_TMPDIR=" + dir, "TMUX=" + HostDefaultSocket() + ",1,0", "TMUX_PANE=%3"}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			report := filepath.Join(t.TempDir(), "it's "+strconv.Itoa(i))
			// Only printf and mv run here; the environment names the host on purpose.
			shell := exec.Command("/bin/sh", "-c", PaneReport(report))
			shell.Env = append([]string{"PATH=/usr/bin:/bin"}, test.env...)
			if out, err := shell.CombinedOutput(); err != nil {
				t.Fatalf("report: %v %s", err, out)
			}
			if err := CheckPane(report, test.socket); (err == nil) != test.ok {
				t.Fatalf("check = %v, want ok %v", err, test.ok)
			}
		})
	}
}
