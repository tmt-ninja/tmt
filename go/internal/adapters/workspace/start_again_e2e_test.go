package workspace

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// One member's start fails at a restore. Once the cause is gone the same
// command brings that member back, alone and once (#8731).
func TestTheSameRestoreStartsAMemberAgainWhoseStartFailed(t *testing.T) {
	for _, way := range []struct {
		name, from, to string
		saved          bool
	}{{"where they were", "", "", false}, {"in the built-in host", "", "pty", false},
		{"from there in tmux", "pty", "tmux", true}, {"from there in tmux, not saved since", "pty", "tmux", false}} {
		t.Run(way.name, func(t *testing.T) {
			withScaleTeamIn(t, shortWorld, func(t *testing.T, w *restoreWorld, team *scaleTeam) {
				defer func() {
					w.stop() // The check for leftovers wants the tmux half gone too.
					w.stopAll(team.onBuiltin())
				}()
				failing := team.members[4]
				broken := filepath.Join(w.wrapperDir, "claude.broken")
				if way.from != "" {
					for _, name := range team.members {
						w.requireOK(w.run(restoreRun{outside: true, limit: 30 * time.Second}, "resume", "--move", "--host", way.from, "--", name), "move "+name)
					}
					w.savedOnBuiltin(team.members...)
				} else {
					team.settleSnapshot()
				}
				w.reboot()
				if err := os.WriteFile(broken, []byte(team.conversations()[failing]), 0600); err != nil {
					t.Fatal(err)
				}
				person := restoreRun{outside: true, limit: 90 * time.Second}
				if way.to == "tmux" {
					w.tmux("new-session", "-d", "-s", "0", "-x", "150", "-y", "80", "-c", w.workspace, "-n", "own", "-e", "PATH="+w.paneEnv)
					w.adoptServer()
					person.outside, person.pane = false, w.tmuxTrim("display-message", "-p", "#{pane_id}")
				}
				var host []string
				if way.to != "" {
					host = []string{"--host", way.to}
				}
				panes := 0
				restore := func(round string, exit int, want ...string) {
					t.Helper()
					var restored restoredEverybody
					res := w.runJSON(person, &restored, append([]string{"workspace", "restore"}, host...)...)
					if way.to == "" {
						w.adoptServer()
					}
					started := restored.started()
					slices.Sort(started)
					if res.ExitCode != exit || !slices.Equal(started, want) {
						t.Fatalf("%s: exit %d, want %d; started %v, want %v\n%s%s", round, res.ExitCode, exit, started, want, res.Stdout, res.Stderr)
					}
					if way.to == "tmux" {
						now := len(strings.Fields(w.tmuxTrim("list-panes", "-a", "-F", "#{pane_id}")))
						if panes != 0 && now != panes {
							t.Fatalf("%s: %d panes, before it %d", round, now, panes)
						}
						panes = now
						if way.saved {
							team.event() // the next restore finds this host's own save
						}
					}
				}
				others := slices.DeleteFunc(slices.Clone(team.members), func(name string) bool { return name == failing })
				restore("the first restore", 1, others...)
				restore("while the cause is still there", 1)
				if err := os.Remove(broken); err != nil {
					t.Fatal(err)
				}
				restore("after the repair", 0, failing)
				restore("the one after that", 0)
			})
		})
	}
}
