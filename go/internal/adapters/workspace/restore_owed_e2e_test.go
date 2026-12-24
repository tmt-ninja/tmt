package workspace

import (
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Two sessions are closed one after the other, the computer restarts, new
// members start and push the old saves out, two members are taken out, and the
// computer restarts again (#8959). One plain restore brings back everybody but
// those two, each once.
func TestOneRestoreBringsBackEverybodyWhoIsOwed(t *testing.T) {
	withScaleTeam(t, func(t *testing.T, w *restoreWorld, team *scaleTeam) {
		unbound, stopped := team.members[1], team.members[2]
		w.requireOK(w.run(restoreRun{pane: team.paneOf(unbound)}, "unbind"), "unbind a member")
		for _, session := range []string{"core", "gui"} {
			team.closeSession(session)
			team.event()
		}
		team.crash()

		// Nobody restores: a person starts new members on a new server.
		world := []string{"-c", w.workspace, "-e", "PATH=" + w.paneEnv, "-e", "HOME=" + filepath.Join(w.root, "home"), "-e", w.rt.homeKey + "=" + w.globalDir}
		w.tmux(append([]string{"new-session", "-d", "-s", "fresh", "-x", "150", "-y", "50"}, world...)...)
		w.adoptServer()
		want := slices.Concat(team.members[:1], team.members[3:])
		for _, name := range []string{"new-0", "new-1", "new-2", "new-3", "new-4", "new-5"} {
			pane := w.tmuxTrim(append([]string{"new-window", "-d", "-t", "=fresh:", "-n", name, "-P", "-F", "#{pane_id}"}, world...)...)
			w.tmux("send-keys", "-t", pane, shellWord(w.rt.executable)+" run --save "+name+" claude", "Enter")
			w.waitFor(20*time.Second, name+" to run", func() bool { return team.live()[name] != "" && team.remembered()[name] })
			want = append(want, name)
		}
		slices.Sort(want)
		w.requireOK(w.run(restoreRun{outside: true}, "stop", stopped), "stop a member that has ended")
		team.crash()

		// One that only an older save holds waits for a person's agreement.
		waits := team.members[9]
		options := func(document string) {
			t.Helper()
			w.exec(`UPDATE identity_start_options SET options=? WHERE identity_id=(SELECT id FROM identities WHERE name=?)`, document, waits)
		}
		options(`{"names":["--settings"]}`)
		want = slices.DeleteFunc(want, func(name string) bool { return name == waits })

		var ended []string
		withoutAgent := func() bool { return false } // the member stopped last is named, with its way back
		left := 0                                    // windows that stay closed
		var told []restoredMember
		restore := func() []string {
			t.Helper()
			var restored restoredEverybody
			res := w.runJSON(restoreRun{outside: true, limit: 90 * time.Second}, &restored, "workspace", "restore")
			told = slices.DeleteFunc(restored.rows(), func(row restoredMember) bool { return row.Name != waits })
			partial := 0
			if len(told) == 1 && told[0].Status == "needs_you" {
				partial = 1
			}
			if res.ExitCode != partial {
				team.logUnstarted(restored.rows())
				t.Fatalf("a plain restore ended with %d, want %d: %s%s", res.ExitCode, partial, res.Stdout, res.Stderr)
			}
			w.adoptServer()
			started := restored.started()
			if len(started) != 0 && len(started) != len(want) {
				t.Logf("the restore: %s%s", res.Stdout, res.Stderr)
			}
			ended = nil
			for _, member := range restored.EndedBefore {
				ended = append(ended, member.Name)
			}
			slices.Sort(ended)
			withoutAgent = func() bool {
				for _, member := range restored.Missing {
					if member.Name == want[0] {
						return member.Reason == "pane_without_agent" && strings.HasSuffix(member.NextStep, " resume -- "+want[0])
					}
				}
				return false
			}
			left = 0
			for _, save := range restored.WindowsNotOpened {
				left += save.Windows
			}
			slices.Sort(started)
			return started
		}
		if started := restore(); !slices.Equal(started, want) {
			t.Fatalf("started %v\nwant    %v", started, want)
		}
		if !slices.Equal(ended, team.members[8:21]) {
			t.Fatalf("ended before the last save: %v, want the two closed sessions", ended)
		}
		// Only the newest save has the new session's first window, a plain one.
		fresh := func() int {
			return len(strings.Fields(w.tmuxTrim("list-windows", "-t", "=fresh:", "-F", "#{window_id}")))
		}
		if left != 0 || fresh() != 7 {
			t.Fatalf("%d windows stay closed and the new session has %d, want its first one and six members", left, fresh())
		}
		if running := team.live(); len(running) != len(want) || running[unbound] != "" || running[stopped] != "" {
			t.Fatalf("running after the restore: %v", running)
		}
		if len(told) != 1 || told[0].Status != "needs_you" || !strings.Contains(told[0].Message, " resume --accept-missing-options -- "+waits) {
			t.Fatalf("%s waits for an agreement: %+v", waits, told)
		}
		if again := restore(); len(again) != 0 || len(team.live()) != len(want) || fresh() != 7 {
			t.Fatalf("the second restore started %v; running %v; the new session has %d windows", again, team.live(), fresh())
		}

		// The launch and the agent of two are killed, and of one no agent was ever
		// recorded, as after a start that failed. Their panes go on as shells (#9137).
		shells := want[1:3]
		team.killAgents(shells...)
		team.edit("UPDATE bindings SET runtime_state='unknown', runtime_pid=NULL, runtime_start_identity=NULL, observed_provider_session_id=NULL, launch_owner_pid=NULL, launch_owner_start_identity=NULL, last_transition=NULL WHERE identity_id=(SELECT id FROM identities WHERE name=?)", shells[1])
		places := team.live()
		if started := restore(); !slices.Equal(started, shells) {
			t.Fatalf("the restore after two agents were killed started %v, want %v", started, shells)
		}
		if running := team.live(); len(running) != len(want) || running[shells[0]] != places[shells[0]] || fresh() != 7 {
			t.Fatalf("the two did not come back in their panes: %v, before %v", running, places)
		}
		if again := restore(); len(again) != 0 {
			t.Fatalf("the restore after that started %v", again)
		}

		// A person stops one, and its pane goes on as a shell (#9129).
		w.requireOK(w.run(restoreRun{outside: true, limit: 30 * time.Second}, "stop", want[0]), "stop a member in its open pane")
		if again := restore(); len(again) != 0 || !withoutAgent() {
			t.Fatalf("the restore after a stop started %v; the stopped member is named with its way back: %t", again, withoutAgent())
		}
		options("{}")
		if later := restore(); !slices.Equal(later, []string{waits}) || len(team.live()) != len(want) {
			t.Fatalf("with its options known, the restore started %v; running %v", later, team.live())
		}
	})
}

// killAgents ends the launches and agents of these members without a farewell.
func (s *scaleTeam) killAgents(names ...string) {
	s.w.t.Helper()
	db, err := sql.Open("sqlite", readOnlyOracleDSN(s.w.database()))
	if err != nil {
		s.w.t.Fatal(err)
	}
	defer db.Close()
	for _, name := range names {
		var owner, agent int
		if err := db.QueryRowContext(s.w.ctx, `SELECT b.launch_owner_pid, b.runtime_pid FROM bindings b JOIN identities i ON i.id = b.identity_id
			WHERE i.name = ? AND b.runtime_state = 'running' AND b.server_pid = ?`, name, s.w.serverPID).Scan(&owner, &agent); err != nil {
			s.w.t.Fatalf("the processes of %s: %v", name, err)
		}
		for _, pid := range []int{owner, agent} { // The launch first, or it records the end.
			program, err := os.FindProcess(pid)
			if err == nil {
				err = program.Kill()
			}
			if err != nil {
				s.w.t.Fatalf("end process %d of %s: %v", pid, name, err)
			}
		}
	}
}

func (s *scaleTeam) edit(statement string, args ...any) {
	s.w.t.Helper()
	db, err := sql.Open("sqlite", s.w.database())
	if err != nil {
		s.w.t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(s.w.ctx, statement, args...); err != nil {
		s.w.t.Fatal(err)
	}
}
