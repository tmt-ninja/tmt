package workspace

import (
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// restoredEverybody is the part of a plain restore's document read here.
type restoredEverybody struct {
	Status  string
	Members []restoredMember // of the built-in host, when that comes first
	Revival []restoredMember // of a tmux server, when that comes first
	Panes   []restoredMember // opened in a host that did not save them, when that comes first
	Others  []struct {
		Status  string
		Panes   []restoredMember
		Members []restoredMember
		Revival []restoredMember
	}
	Missing []struct {
		Name, Reason string
		Host         *string
		NextStep     string
	}
	EndedBefore []struct{ Name, NextStep string }

	WindowsNotOpened []struct {
		Generation string
		Windows    int
	}
}

func (r restoredEverybody) rows() []restoredMember {
	rows := slices.Concat(r.Members, r.Revival, r.Panes)
	for _, other := range r.Others {
		rows = slices.Concat(rows, other.Members, other.Revival, other.Panes)
	}
	return rows
}

func (r restoredEverybody) started() (names []string) {
	for _, row := range r.rows() {
		if row.Status == "started" {
			names = append(names, row.Name)
		}
	}
	return names
}

// Members of one team run on two hosts and the computer restarts (#8844). One
// plain restore brings each one back where they were, also the member whose
// session was closed before, and starts nobody twice when it is asked again.
func TestOnePlainRestoreBringsEveryMemberBackOnEveryHost(t *testing.T) {
	withScaleTeamIn(t, shortWorld, func(t *testing.T, w *restoreWorld, team *scaleTeam) {
		moved, closed := team.members[:3], team.members[scaleMembers-1]
		builtin := slices.Clone(moved)
		defer func() {
			w.stop() // The check for leftovers wants the tmux half gone too.
			w.stopAll(builtin)
		}()
		for _, name := range moved {
			w.requireOK(w.run(restoreRun{outside: true, limit: 30 * time.Second}, "resume", "--move", "--host", "pty", "--", name), "resume "+name)
		}
		team.closeSession("tui")
		team.settleSnapshot()
		w.savedOnBuiltin(moved...)
		w.reboot()

		check := func(round string, starts int) {
			t.Helper()
			var restored restoredEverybody
			w.requireOK(w.runJSON(restoreRun{outside: true, limit: 90 * time.Second}, &restored, "workspace", "restore"), round)
			w.adoptServer()
			if started := restored.started(); len(started) != starts {
				t.Fatalf("%s started %d members, want %d: %v", round, len(started), starts, started)
			}
			if len(restored.Missing) != 0 {
				t.Fatalf("%s: missing = %+v", round, restored.Missing)
			}
			if starts != 0 && (len(restored.EndedBefore) != 1 || restored.EndedBefore[0].Name != closed || !strings.HasSuffix(restored.EndedBefore[0].NextStep, " stop "+closed)) {
				t.Fatalf("%s: ended before = %+v, want only %s", round, restored.EndedBefore, closed)
			}
			if tmux, builtin := len(team.live()), team.onBuiltin(); tmux != scaleMembers-len(moved) || !slices.Equal(builtin, moved) {
				t.Fatalf("%s: %d members run in tmux and %v on the built-in host", round, tmux, builtin)
			}
		}
		check("the first plain restore", scaleMembers)
		check("the second plain restore", 0)
		w.requireOK(w.run(restoreRun{outside: true, limit: 30 * time.Second}, "resume", "--move", "--host", "pty", "--", closed), "move the last one")
		builtin = append(builtin, closed)
		w.savedOnBuiltin(closed)
		if running := team.onBuiltin(); !slices.Equal(running, builtin) {
			t.Fatalf("on the built-in host run %v, want %v", running, builtin)
		}

		// What the built-in host saved opens in tmux too: one member that was
		// stopped starts there, and the others stay where they run.
		var shown struct{ Generation string }
		w.requireOK(w.runJSON(restoreRun{outside: true}, &shown, "workspace", "show", "--host", "pty"), "the built-in workspace")
		w.requireOK(w.run(restoreRun{outside: true, limit: 30 * time.Second}, "stop", "--close", moved[0]), "stop one member")
		var opened openedTeam
		w.requireOK(w.runJSON(restoreRun{pane: w.tmuxTrim("display-message", "-p", "#{pane_id}"), limit: 60 * time.Second}, &opened,
			"workspace", "restore", "--host", "tmux", shown.Generation), "open the built-in workspace in tmux")
		statuses := map[string]string{}
		for _, pane := range opened.Panes {
			statuses[pane.Name] = pane.Status
		}
		if len(statuses) != len(builtin) || statuses[moved[0]] != "started" || statuses[moved[1]] != "skipped" || statuses[closed] != "skipped" {
			t.Fatalf("the built-in workspace in tmux: %v", statuses)
		}
		builtin = builtin[1:]
		if running := team.onBuiltin(); !slices.Equal(running, builtin) {
			t.Fatalf("on the built-in host run %v, want %v", running, builtin)
		}
	})
}

// A named host says where, never whose (#8731): members of two hosts all come
// back in it, though it saved a workspace of its own, and so they do on the way
// back.
func TestANamedHostTakesTheMembersOfEveryHost(t *testing.T) {
	withScaleTeamIn(t, shortWorld, func(t *testing.T, w *restoreWorld, team *scaleTeam) {
		everybody := slices.Sorted(slices.Values(team.members))
		moved := team.members[:3]
		defer func() {
			w.stop() // The check for leftovers wants the tmux half gone too.
			w.stopAll(team.onBuiltin())
		}()
		for _, name := range moved {
			w.requireOK(w.run(restoreRun{outside: true, limit: 30 * time.Second}, "resume", "--move", "--host", "pty", "--", name), "resume "+name)
		}
		team.settleSnapshot()
		w.savedOnBuiltin(moved...)
		w.reboot()
		own := func() restoreRun {
			t.Helper()
			w.tmux("new-session", "-d", "-s", "0", "-x", "150", "-y", "80", "-c", w.workspace, "-n", "own", "-e", "PATH="+w.paneEnv)
			w.adoptServer()
			return restoreRun{pane: w.tmuxTrim("display-message", "-p", "#{pane_id}"), limit: 90 * time.Second}
		}
		person := own()
		restore := func(round, host string, starts int) {
			t.Helper()
			var restored restoredEverybody
			w.requireOK(w.runJSON(person, &restored, "workspace", "restore", "--host", host), round)
			if started := restored.started(); host == "pty" && len(started) != starts || len(restored.Missing) != 0 {
				t.Fatalf("%s started %d members, want %d; missing = %+v", round, len(started), starts, restored.Missing)
			}
		}
		restore("the restore in the built-in host", "pty", len(everybody))
		if running := team.onBuiltin(); !slices.Equal(running, everybody) {
			t.Fatalf("on the built-in host run %v, want %v", running, everybody)
		}
		restore("the second restore there", "pty", 0)
		w.savedOnBuiltin(everybody...)
		w.reboot()
		person = own()
		restore("the way back to tmux", "tmux", len(everybody))
		if running := slices.Sorted(maps.Keys(team.live())); !slices.Equal(running, everybody) {
			t.Fatalf("in tmux run %v, want %v", running, everybody)
		}
	})
}

// A restore with new conversations says so before it starts anybody, and the
// command it keeps for a member opens the conversation from before.
func TestARestoreWithNewConversationsKeepsTheWayBack(t *testing.T) {
	withScaleTeamIn(t, shortWorld, func(t *testing.T, w *restoreWorld, team *scaleTeam) {
		before := team.conversations()
		defer func() {
			w.stop()
			w.stopAll(team.onBuiltin())
		}()
		w.reboot()
		res := w.run(restoreRun{outside: true, limit: 90 * time.Second}, "workspace", "restore", "--host", "pty", "--fresh")
		w.requireOK(res, "the restore")
		root := home.Root{Dir: w.globalDir}
		file := filepath.Join(w.globalDir, earlierFile)
		if text := string(res.Stderr); !strings.HasPrefix(text, fmt.Sprintf("%d members start in a new conversation.", scaleMembers)) || !strings.Contains(text, file) {
			t.Fatalf("before the start the restore said: %s", text)
		}
		commands, after := earlierCommands(t, root), team.conversations()
		if len(commands) != scaleMembers {
			t.Fatalf("%d commands are kept, want %d", len(commands), scaleMembers)
		}
		member := team.members[1]
		if after[member] == before[member] {
			t.Fatal("the member did not begin a new conversation")
		}
		w.requireOK(w.run(restoreRun{outside: true, limit: 30 * time.Second}, "stop", "--close", member), "stop")
		w.tmux("new-session", "-d", "-s", "0", "-x", "200", "-y", "50", "-c", w.workspace, "-e", "PATH="+w.paneEnv,
			"-e", "HOME="+filepath.Join(w.root, "home"), "-e", w.rt.homeKey+"="+w.globalDir)
		w.adoptServer()
		pane := w.tmuxTrim("display-message", "-p", "#{pane_id}")
		if err := os.Symlink(w.rt.executable, filepath.Join(w.wrapperDir, flavor.Binary)); err != nil && !errors.Is(err, os.ErrExist) {
			t.Fatal(err)
		}
		w.tmux("send-keys", "-t", pane, "-l", commands[member])
		w.tmux("send-keys", "-t", pane, "Enter")
		w.waitFor(20*time.Second, "the earlier conversation to be back", func() bool {
			return team.live()[member] != "" && team.conversations()[member] == before[member]
		})
	})
}

// savedOnBuiltin waits for the built-in host's save, which follows a member's
// first own report, so that has settled too.
func (w *restoreWorld) savedOnBuiltin(names ...string) {
	w.t.Helper()
	w.waitFor(20*time.Second, strings.Join(names, ", ")+" to be saved on the built-in host", func() bool {
		res := w.run(restoreRun{outside: true}, "workspace", "show", "--host", "pty", "--json")
		return res.ExitCode == 0 && !slices.ContainsFunc(names, func(name string) bool { return !strings.Contains(string(res.Stdout), `"`+name+`"`) })
	})
}

// onBuiltin lists the members that run on the built-in host.
func (s *scaleTeam) onBuiltin() (names []string) {
	s.w.t.Helper()
	db, err := sql.Open("sqlite", readOnlyOracleDSN(s.w.database()))
	if err != nil {
		s.w.t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.QueryContext(s.w.ctx, `SELECT i.name FROM bindings b JOIN identities i ON i.id = b.identity_id
		WHERE b.transport = 'pty' AND b.runtime_state = 'running' ORDER BY i.name`)
	if err != nil {
		s.w.t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			s.w.t.Fatal(err)
		}
		names = append(names, name)
	}
	return names
}

// reboot ends this world's tmux server and then every program it started, by
// process ID and without a farewell.
func (w *restoreWorld) reboot() {
	w.t.Helper()
	w.crashServer()
	w.waitFor(20*time.Second, "every program of this world to be gone", func() bool {
		res, err := clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: "/bin/ps", Args: []string{"-A", "-o", "pid=,args="},
			Env: w.env(restoreRun{outside: true}), Timeout: 5 * time.Second, MaxOut: 4 << 20})
		if err != nil || res.ExitCode != 0 {
			w.t.Fatalf("list processes: exit %d, %v", res.ExitCode, err)
		}
		left := 0
		for line := range strings.Lines(string(res.Stdout)) {
			pid, args, _ := strings.Cut(strings.TrimSpace(line), " ")
			id, err := strconv.Atoi(pid)
			if err != nil || id == os.Getpid() || !strings.Contains(args, w.root+"/") && !strings.Contains(args, w.rt.executable) {
				continue
			}
			left++
			if program, err := os.FindProcess(id); err == nil {
				_ = program.Kill()
			}
		}
		return left == 0
	})
	if w.alive() {
		w.t.Fatal("the tmux server of this world outlived its restart")
	}
}
