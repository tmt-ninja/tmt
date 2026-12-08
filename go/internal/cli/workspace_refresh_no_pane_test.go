package cli

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Native adapters/src/workspace/tests.rs:476
// command_without_selected_tmux_pane_creates_no_snapshot_or_database: a
// command that runs with TMUX set and no pane refreshes nothing: no tmux is
// asked, and neither the home directory nor the database is created. Both
// the timed refresh and the event capture.
func TestWorkspaceRefreshWithoutASelectedTmuxPaneCreatesNoSnapshotOrDatabase(t *testing.T) {
	for _, mode := range []string{"refresh", "event"} {
		dir := filepath.Join(t.TempDir(), "home")
		root := home.Root{Dir: dir, Config: filepath.Join(dir, "config.json"), Database: filepath.Join(dir, "tmt.db")}
		asked := 0
		app := application{tmux: func() (tmux.Client, error) {
			asked++
			return tmux.Client{}, errors.New("no tmux in this row")
		}}
		app.caller.lookup = func(key string) (string, bool) {
			if key == "TMUX" {
				return "/tmp/example/socket,10,0", true
			}
			return "", false
		}
		var at *uint64
		if mode == "refresh" {
			now := uint64(1)
			at = &now
		}
		app.captureCallerWorkspace(t.Context(), root, at)
		if asked != 0 {
			t.Errorf("%s: a tmux client was asked for %d times", mode, asked)
		}
		for _, path := range []string{root.Dir, root.Database} {
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%s: %s exists after the command: %v", mode, path, err)
			}
		}
	}
}
