package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// openedTeam is the part of an open's report these scenarios read.
type openedTeam struct {
	Status     string
	From       struct{ Host, Socket string }
	Generation string
	NotOpened  int
	Members    []restoredMember
	Panes      []struct {
		restoredMember
		Session string
	}
}

// A whole tmux workspace opens in the built-in host: its members run there,
// and opening it again starts nobody twice.
func TestWorkspaceSavedInTmuxOpensInTheBuiltinHost(t *testing.T) {
	withScaleTeamIn(t, shortWorld, func(t *testing.T, w *restoreWorld, team *scaleTeam) {
		team.crash()
		defer w.stopAll(team.members)
		saved := ""
		for _, want := range []struct {
			status string
			round  string
		}{{"started", "first"}, {"skipped", "second"}} {
			var opened openedTeam
			args := []string{"workspace", "restore", "--host", "pty"}
			if saved != "" {
				args = append(args, saved)
			}
			res := w.runJSON(restoreRun{outside: true, limit: 60 * time.Second}, &opened, args...)
			w.requireOK(res, want.round+" open")
			// By now the built-in host has saved a workspace of its own.
			saved = opened.Generation
			counts := map[string]int{}
			for _, member := range opened.Members {
				counts[member.Status]++
			}
			if fmt.Sprint(counts) != fmt.Sprintf("map[%s:%d]", want.status, scaleMembers) || opened.NotOpened != scalePanes-scaleMembers {
				t.Fatalf("%s open = %v, %d not opened: %s", want.round, counts, opened.NotOpened, res.Stdout)
			}
		}
	})
}

// stopAll ends built-in members and the terminals they keep, four at a time.
func (w *restoreWorld) stopAll(names []string) {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(w.ctx), time.Minute)
	defer cancel()
	env := w.env(restoreRun{outside: true})
	var group sync.WaitGroup
	slots := make(chan struct{}, 4)
	for _, name := range names {
		group.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			res, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: w.rt.executable, Args: []string{"stop", "--close", name}, Dir: w.workspace,
				Env: env, Timeout: 20 * time.Second, MaxOut: 1 << 20})
			if err != nil || res.ExitCode != 0 {
				w.t.Errorf("stop %s: exit %d, %v: %s%s", name, res.ExitCode, err, res.Stdout, res.Stderr)
			}
		})
	}
	group.Wait()
	w.endLeftovers()
}

// endLeftovers gives the ended programs a moment, then ends what is left of
// this world by process ID: a built-in member outlives the test that started it.
func (w *restoreWorld) endLeftovers() {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(w.ctx), 30*time.Second)
	defer cancel()
	env := w.env(restoreRun{outside: true})
	left := func() map[int]string {
		res, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: "/bin/ps", Args: []string{"-A", "-o", "pid=,args="},
			Env: env, Timeout: 5 * time.Second, MaxOut: 4 << 20})
		if err != nil || res.ExitCode != 0 {
			w.t.Errorf("list processes: exit %d, %v", res.ExitCode, err)
			return nil
		}
		found := make(map[int]string)
		for line := range strings.Lines(string(res.Stdout)) {
			pid, args, _ := strings.Cut(strings.TrimSpace(line), " ")
			if id, err := strconv.Atoi(pid); err == nil && strings.Contains(args, w.root+"/") {
				found[id] = args
			}
		}
		return found
	}
	running := left()
	for end := time.Now().Add(20 * time.Second); len(running) != 0 && time.Now().Before(end); running = left() {
		time.Sleep(100 * time.Millisecond)
	}
	for pid, args := range running {
		w.t.Errorf("still running after its stop: %d %.200s", pid, args)
		if process, err := os.FindProcess(pid); err == nil {
			_ = process.Kill()
		}
	}
}

// A person whose computer restarted types one command. The newest snapshot lacks
// a session closed before that (#8732 row 15): the screen says that its members
// come back too, and picking another workspace has the whole team marked.
func TestAPersonPicksTheFullerWorkspaceWithoutFlags(t *testing.T) {
	withScaleTeam(t, func(t *testing.T, w *restoreWorld, team *scaleTeam) {
		before := team.place()
		team.closeSession("core")
		team.settleSnapshot()
		team.crash()

		w.tmux("new-session", "-d", "-s", "0", "-x", "150", "-y", "80", "-c", w.workspace, "-n", "own", "-e", "PATH="+w.paneEnv,
			"-e", "HOME="+filepath.Join(w.root, "home"), "-e", w.rt.homeKey+"="+w.globalDir)
		w.adoptServer()
		screen := func() string { return w.tmux("-u", "capture-pane", "-p", "-t", "=0:0") }
		step := func(question, answer string) {
			t.Helper()
			// A question drops what was typed before it, so an answer waits until it is asked.
			ready := func(shown string) bool {
				return strings.Contains(shown, question) && (answer == "" || strings.HasSuffix(strings.TrimSpace(shown), "q = stop]"))
			}
			for end := time.Now().Add(20 * time.Second); !ready(screen()); time.Sleep(50 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatalf("no %q on the screen:\n%s", question, screen())
				}
			}
			if answer != "" {
				w.tmux("send-keys", "-t", "=0:0", answer)
			}
		}
		// The typed line, which wraps by the length of its path, never has "exit=".
		w.tmux("send-keys", "-t", "=0:0", shellWord(w.rt.executable)+` workspace restore; echo ex""it=$?`, "Enter")
		step("had ended before the last save", "")
		step("4  another saved workspace", "4")
		w.tmux("send-keys", "-t", "=0:0", "Enter")
		step("(most complete)", "Enter")
		step("22 members will start", "Enter")
		step("\nexit=", "")
		shown := screen()
		if strings.Contains(shown, "still starting") {
			for _, pane := range strings.Fields(w.tmux("list-panes", "-a", "-F", "#{pane_id}")) {
				t.Logf("pane %s:\n%s", pane, strings.TrimSpace(w.tmux("-u", "capture-pane", "-p", "-t", pane)))
			}
			t.Logf("the members:\n%s", w.run(restoreRun{outside: true}, "ls", "--json").Stdout)
		}
		// The anchor never had an agent. A save that holds it says so with exit 1.
		if want := map[bool]string{true: "\nexit=1", false: "\nexit=0"}[strings.Contains(shown, "anchor (tmux)")]; !strings.Contains(shown, want) {
			t.Errorf("the restore did not end with %q", want)
		}
		t.Logf("the person saw:\n%s", shown)
		for _, want := range []string{"37 panes  (most complete)", "1  everybody, each where they were", "you are here", "member-00: resumed"} {
			if !strings.Contains(shown, want) {
				t.Errorf("the screen does not say %q", want)
			}
		}
		if strings.Contains(shown, "resume -- member-") {
			t.Error("the end of the screen names a member as missing")
		}
		if n := strings.Count(shown, "member-00"); n != 1 {
			t.Errorf("the screen names member-00 %d times", n)
		}
		w.tmux("kill-session", "-t", "=0")
		team.requirePlace("after the guided restore", before)
	})
}
