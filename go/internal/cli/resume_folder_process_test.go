//go:build darwin || linux

package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

const saysItsFolder = "worker starts in its own folder "

// startedIn checks the folder of the last start, and that nobody else started.
func (w *restartWorld) startedIn(starts int, folder string) {
	w.t.Helper()
	if given := w.given(); len(given) != starts || given[starts-1].Folder != folder {
		w.t.Fatalf("want start %d in %s: %+v", starts, folder, given)
	}
}

// clearly is the screen of a pane without its line breaks.
func (w *restartWorld) clearly(pane string) string {
	return strings.ReplaceAll(w.screen(pane), "\n", "")
}

// Claude finds a conversation only from the folder it began in (#9055).
func TestAResumeStartsInTheFolderOfItsConversation(t *testing.T) {
	t.Setenv("TMPDIR", "/tmp")
	bin := t.TempDir()
	tmt := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, t.Context(), tmt, "../../cmd/tmt")
	buildPrivateFixture(t, t.Context(), filepath.Join(bin, "claude"), "../../test/fixtures/fakeagent")
	tmuxtest.TraceWrapper(t, bin)
	run := func(name string, body func(t *testing.T, w *restartWorld, home string)) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			world, err := os.MkdirTemp("/tmp", "tmt-rf-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(world) })
			if world, err = filepath.EvalSymlinks(world); err != nil {
				t.Fatal(err)
			}
			w := newRestartWorldIn(t, world, tmt, bin)
			w.mode("claude-folders", true)
			// A name that a shell would change.
			home := filepath.Join(world, "my $(touch x) project")
			for _, dir := range []string{home, filepath.Join(world, "shared")} {
				if err := os.Mkdir(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			body(t, w, home)
			if _, err := os.Stat(filepath.Join(home, "x")); err == nil {
				t.Error("a shell read the name of the folder")
			}
		})
	}
	begin := func(w *restartWorld, home, options string) string {
		w.t.Helper()
		pane := w.terminal()
		w.say(pane, "cd '"+home+"'; "+w.tmt+" run --save "+options+"worker claude --add-dir ../shared")
		w.until("worker started", func() bool { return len(w.given()) == 1 })
		w.until("worker idle", func() bool {
			member := w.member("worker")
			return member.RunningDriver == "claude" && member.Session.Activity.State == "idle"
		})
		w.startedIn(1, home)
		return pane
	}

	run("in tmux", func(t *testing.T, w *restartWorld, home string) {
		first := begin(w, home, "")
		w.quit("worker", first)
		w.backAtShell(first)
		second := w.terminal()
		w.say(second, "clear; "+w.tmt+" resume worker")
		w.idle("worker", "claude", second)
		w.startedIn(2, home)
		w.gave(2, "claude", "--add-dir", "../shared")
		if screen := w.clearly(second); strings.Count(screen, saysItsFolder) != 1 {
			t.Fatalf("not said once:\n%s", w.screen(second))
		}
		// tmux and a workspace save see the folder of the launcher.
		if seen := strings.TrimSpace(w.server.Run("display-message", "-p", "-t", second, "#{pane_current_path}")); seen != home {
			t.Fatalf("the pane is in %q", seen)
		}
		w.done(w.restart("worker"))
		w.startedIn(3, home)

		// A link to the folder is the same folder.
		w.quit("worker", second)
		w.backAtShell(second)
		if err := os.Symlink(home, filepath.Join(w.dir, "link")); err != nil {
			t.Fatal(err)
		}
		w.say(second, "cd link; clear; "+w.tmt+" resume worker")
		w.idle("worker", "claude", second)
		w.startedIn(4, home)
		if strings.Contains(w.clearly(second), saysItsFolder) {
			t.Fatalf("said, although it is the same folder:\n%s", w.screen(second))
		}
		// A new conversation begins where the person stands.
		w.quit("worker", second)
		w.backAtShell(second)
		w.say(second, "cd ..; clear; "+w.tmt+" resume --new worker")
		w.idle("worker", "claude", second)
		w.startedIn(5, w.dir)
	})
	run("nothing stops when the folder is gone", func(t *testing.T, w *restartWorld, home string) {
		first := begin(w, home, "")
		agent := w.agentOf(first)
		if err := os.Rename(home, home+"-away"); err != nil {
			t.Fatal(err)
		}
		if answer := w.run(1, "restart", "--json", "--", "worker"); !strings.Contains(answer, `"reason":"folder_unusable"`) {
			t.Errorf("restart: %s", answer)
		}
		second := w.terminal()
		w.say(second, "clear; "+w.tmt+" resume --move worker; echo status $?")
		w.shows(second, "status 1")
		if screen := w.clearly(second); !strings.Contains(screen, "nothing was stopped") || !strings.Contains(screen, "is missing or cannot be entered") {
			t.Errorf("move:\n%s", w.screen(second))
		}
		if now := w.agentOf(first); now != agent || len(w.given()) != 1 || len(w.ended()) != 0 {
			t.Fatalf("agent %s, was %s; ended %+v, given %+v", now, agent, w.ended(), w.given())
		}
		if err := os.Rename(home+"-away", home); err != nil {
			t.Fatal(err)
		}
		w.say(second, "clear; "+w.tmt+" resume --move worker")
		w.idle("worker", "claude", second)
		w.startedIn(2, home)
	})
	run("in a new built-in terminal and in the one that is kept", func(t *testing.T, w *restartWorld, home string) {
		w.endBuiltInLater()
		begin(w, home, "--host pty ")
		place := w.member("worker").Pane
		again := func(starts int) {
			t.Helper()
			w.until("worker runs again", func() bool {
				member := w.member("worker")
				return len(w.given()) == starts && member.RunningDriver == "claude" && member.Session.Activity.State == "idle"
			})
			w.startedIn(starts, home)
			_, launcher, _ := w.builtInProcesses()
			if got := w.workingFolder(launcher); got != home {
				t.Errorf("the launcher is in %s; want %s", got, home)
			}
		}
		back := func(starts int) string {
			t.Helper()
			if _, said := w.detached("resume", "--host", "pty", "--", "worker"); strings.Count(said, saysItsFolder) != 1 {
				t.Errorf("not said once: %s", said)
			}
			again(starts)
			return w.member("worker").Pane
		}
		w.run(0, "stop", "worker")
		supervisor, _, _ := w.builtInProcesses()
		w.system("/bin/kill", "-TERM", supervisor)
		w.until("the terminal closed", func() bool { left, _, _ := w.builtInProcesses(); return left == "" })
		opened := back(2)
		if opened == place {
			t.Error("the closed terminal was kept")
		}
		w.run(0, "stop", "worker")
		if now := back(3); now != opened {
			t.Errorf("it moved from %s to %s", opened, now)
		}
	})
	run("a folder that is not known is named as the cause", func(t *testing.T, w *restartWorld, home string) {
		first := begin(w, home, "")
		w.quit("worker", first)
		w.backAtShell(first)
		if _, err := w.database().ExecContext(w.ctx, "UPDATE identity_start_options SET options = '{}'"); err != nil {
			t.Fatal(err)
		}
		second := w.terminal()
		w.say(second, "clear; "+w.tmt+" resume worker; echo status $?")
		w.shows(second, "status 1")
		if screen := w.clearly(second); !strings.Contains(screen, "only from the folder it began in") {
			t.Fatalf("the cause is not named:\n%s", w.screen(second))
		}
		w.say(second, "cd '"+home+"'; clear; "+w.tmt+" resume worker")
		w.idle("worker", "claude", second)
		w.startedIn(3, home)
	})
}

// workingFolder asks the system for the folder that a process is in.
func (w *restartWorld) workingFolder(pid string) string {
	w.t.Helper()
	if runtime.GOOS == "linux" {
		folder, err := os.Readlink("/proc/" + pid + "/cwd")
		if err != nil {
			w.t.Fatal(err)
		}
		return folder
	}
	for line := range strings.Lines(w.system("/usr/sbin/lsof", "-a", "-p", pid, "-d", "cwd", "-Fn")) {
		if folder, ok := strings.CutPrefix(strings.TrimSpace(line), "n"); ok {
			return folder
		}
	}
	w.t.Fatal("lsof names no folder of process " + pid)
	return ""
}
