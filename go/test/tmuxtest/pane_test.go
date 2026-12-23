package tmuxtest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

func TestCheckPaneRefusesAPaneThatCouldReachTheHost(t *testing.T) {
	guard, dir := os.Getenv(invoke.TmuxGuardEnv), os.Getenv("TMUX_TMPDIR")
	private := filepath.Join(t.TempDir(), "s")
	hostDir := filepath.Dir(filepath.Dir(HostDefaultSocket()))
	for _, test := range []struct {
		name, socket             string
		guard, dir, tmux, paneID string
		ok                       bool
	}{
		{name: "guarded", guard: guard, dir: dir, ok: true},
		{name: "private tmux", socket: private, guard: guard, dir: dir, tmux: private + ",1,0", paneID: "%0", ok: true},
		{name: "built from scratch"},
		{name: "no private directory", guard: guard},
		{name: "host directory", guard: guard, dir: hostDir},
		{name: "inherited pane", guard: guard, dir: dir, paneID: "%3"},
		{name: "another server", socket: private, guard: guard, dir: dir, tmux: HostDefaultSocket() + ",1,0", paneID: "%3"},
	} {
		t.Run(test.name, func(t *testing.T) {
			// PaneReport itself runs in the first pane of every world.
			report := filepath.Join(t.TempDir(), "report")
			lines := strings.Join([]string{test.guard, test.dir, test.tmux, test.paneID, ""}, "\n")
			if err := os.WriteFile(report, []byte(lines), 0600); err != nil {
				t.Fatal(err)
			}
			if err := CheckPane(report, test.socket); (err == nil) != test.ok {
				t.Fatalf("check = %v, want ok %v", err, test.ok)
			}
		})
	}
}
