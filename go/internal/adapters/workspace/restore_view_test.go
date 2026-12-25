package workspace

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// The person closes a member's own session while a view of it is open. What is
// saved before, during and after that names the member once, and a restore of any
// of the three opens no second one.
func TestWorkspaceRestoreKnowsASessionThatLivesOnInAView(t *testing.T) {
	for _, moment := range []string{"before", "during", "after"} {
		t.Run(moment, func(t *testing.T) {
			withRestoreWorld(t, func(t *testing.T, w *restoreWorld) {
				w.nameCaptured(restoreRun{}, nil, "Kept")
				view := flavor.Binary + "-view-one"
				var recorded any
				capture := func(when string) {
					if when == moment {
						if when != "before" { // The first name has saved that.
							w.nameCaptured(restoreRun{}, nil, "Kept")
						}
						saved := w.readSnapshot()
						if sessions := asMaps(saved["sessions"]); len(sessions) != 1 || sessions[0]["name"] != "e2e" || len(asMaps(saved["panes"])) != 1 {
							t.Fatalf("saved %s: %v", when, saved)
						}
						recorded = asMaps(saved["sessions"])[0]["id"]
						if live := w.tmuxTrim("list-sessions", "-F", "#{session_id}"); recorded != live {
							t.Fatalf("saved %s: session %v, want %s", when, recorded, live)
						}
					}
				}
				capture("before")
				w.tmux("new-session", "-d", "-t", "e2e", "-s", view)
				w.tmux("set-option", "-t", view, w.option("view-of"), "e2e")
				w.tmux("kill-session", "-t", "=e2e")
				capture("during")
				w.tmux("rename-session", "-t", "="+view, "e2e")
				capture("after")
				panes := w.tmux("list-panes", "-a", "-F", "#{session_name} #{pane_id} #{pane_pid}")
				var result layoutRestore
				res := w.runJSON(restoreRun{outside: true}, &result, "workspace", "restore", "--layout-only", "--socket", w.socket)
				w.requireOK(res, "restore")
				if len(result.Sessions) != 1 || result.Sessions[0].Recorded != recorded || result.Sessions[0].Action != "skip_existing" {
					t.Fatalf("restore = %s", res.Stdout)
				}
				if now := w.tmux("list-panes", "-a", "-F", "#{session_name} #{pane_id} #{pane_pid}"); now != panes {
					t.Fatalf("panes were %q and are %q", panes, now)
				}
			})
		})
	}
}
