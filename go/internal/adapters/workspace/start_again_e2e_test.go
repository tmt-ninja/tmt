package workspace

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// One member's start fails at a restore. Once the cause is gone the same
// command brings that member back, alone and once (#8731).
func TestTheSameRestoreStartsAMemberAgainWhoseStartFailed(t *testing.T) {
	for _, way := range []struct {
		name string
		to   []string
	}{{"where they were", nil}, {"in the built-in host", []string{"--host", "pty"}}} {
		t.Run(way.name, func(t *testing.T) {
			withScaleTeamIn(t, shortWorld, func(t *testing.T, w *restoreWorld, team *scaleTeam) {
				defer func() {
					w.stop() // The check for leftovers wants the tmux half gone too.
					w.stopAll(team.onBuiltin())
				}()
				failing := team.members[4]
				broken := filepath.Join(w.wrapperDir, "claude.broken")
				if err := os.WriteFile(broken, []byte(team.conversations()[failing]), 0600); err != nil {
					t.Fatal(err)
				}
				team.settleSnapshot()
				w.reboot()
				restore := func(round string, exit int, want ...string) {
					t.Helper()
					var restored restoredEverybody
					res := w.runJSON(restoreRun{outside: true, limit: 90 * time.Second}, &restored, append([]string{"workspace", "restore"}, way.to...)...)
					if len(way.to) == 0 {
						w.adoptServer()
					}
					started := restored.started()
					slices.Sort(started)
					if res.ExitCode != exit || !slices.Equal(started, want) {
						t.Fatalf("%s: exit %d, want %d; started %v, want %v\n%s%s", round, res.ExitCode, exit, started, want, res.Stdout, res.Stderr)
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
