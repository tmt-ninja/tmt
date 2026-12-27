//go:build darwin || linux

package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

const endedQuestion = "press Enter to leave:"

// terminal opens a person's shell. It has a real terminal of its own.
func (w *restartWorld) terminal() string {
	w.t.Helper()
	return strings.TrimSpace(w.server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-c", w.dir, "-e", "PATH="+w.path, "/bin/sh"))
}

func (w *restartWorld) screen(pane string) string {
	return w.server.Run("capture-pane", "-p", "-J", "-t", pane)
}

func (w *restartWorld) shows(pane, text string) {
	w.t.Helper()
	w.until(pane+" shows "+text, func() bool { return strings.Contains(w.screen(pane), text) })
}

// prompts counts what the agents read from their terminal.
func (w *restartWorld) prompts(text string) (count int) {
	for _, record := range w.records() {
		if record.Kind == "prompt" && record.Prompt == text {
			count++
		}
	}
	return count
}

// answers types into a viewer and waits until the agent has read it.
func (w *restartWorld) answers(pane, text string) {
	w.t.Helper()
	w.say(pane, text)
	w.until("the agent read "+text, func() bool { return w.prompts(text) == 1 })
}

// endBuiltInLater ends the world's built-in member after the test.
func (w *restartWorld) endBuiltInLater() {
	w.t.Helper()
	w.t.Cleanup(func() {
		// Leave every view first. The supervisor ends the member with its terminal.
		for view := range strings.FieldsSeq(w.server.Run("list-panes", "-a", "-F", "#{pane_id}")) {
			w.server.Run("send-keys", "-t", view, "C-\\", "Enter")
		}
		supervisor, _, _ := w.builtInProcesses()
		if supervisor == "" {
			return
		}
		w.system("/bin/kill", "-TERM", supervisor)
		for end := time.Now().Add(10 * time.Second); supervisor != ""; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(end) {
				w.t.Fatalf("supervisor %s did not end", supervisor)
			}
			supervisor, _, _ = w.builtInProcesses()
		}
	})
}

// startBuiltIn runs a member in the built-in host and stays attached to it.
func (w *restartWorld) startBuiltIn(name string) string {
	w.t.Helper()
	pane := w.terminal()
	w.endBuiltInLater()
	w.say(pane, w.tmt+" run --save --host pty --effort medium "+name+" claude")
	w.until(name+" idle", func() bool {
		member := w.member(name)
		return member.RunningDriver == "claude" && member.Session.Activity.State == "idle"
	})
	return pane
}

// resumed checks that the member runs one more time, in the same terminal and
// with the same conversation.
func (w *restartWorld) resumed(name string, before listedMember, starts int) {
	w.t.Helper()
	w.until(name+" runs again", func() bool {
		member := w.member(name)
		return len(w.starts()) == starts && member.RunningDriver == "claude" && member.Session.Activity.State == "idle"
	})
	last, member := w.starts()[starts-1], w.member(name)
	if member.Pane != before.Pane || !last.Resumed || last.Session != before.Resume.Session {
		w.t.Fatalf("not the same place and conversation: %+v, started %+v, before %+v", member, last, before)
	}
}

// builtInProcesses are the world's supervisor, the launcher below it, which
// leads the terminal's process group, and the agent. A missing one is empty.
func (w *restartWorld) builtInProcesses() (supervisor, launcher, agent string) {
	w.t.Helper()
	table := w.system("/bin/ps", "-Aww", "-o", "pid=,ppid=,command=")
	child := func(parent, word string) string {
		for line := range strings.Lines(table) {
			fields := strings.Fields(line)
			if parent != "" && len(fields) > 3 && fields[1] == parent && slices.Contains(fields[2:], word) {
				return fields[0]
			}
		}
		return ""
	}
	for line := range strings.Lines(table) {
		if fields := strings.Fields(line); strings.Contains(line, " __pty-serve "+w.dir+"/") {
			supervisor = fields[0]
		}
	}
	launcher = child(supervisor, "--host")
	return supervisor, launcher, child(launcher, "--settings")
}

func (w *restartWorld) system(path string, args ...string) string {
	w.t.Helper()
	res, err := clitest.RunSpec(context.Background(), ports.ProcessSpec{Path: path, Args: args, Env: w.env, Dir: w.dir, Timeout: 10 * time.Second, MaxOut: 1 << 22})
	if err != nil || res.ExitCode != 0 {
		w.t.Fatalf("%s %q: %v %s", path, args, err, res.Stderr)
	}
	return string(res.Stdout)
}

func TestAnEndedBuiltInMemberStartsAgainInItsTerminal(t *testing.T) {
	bin := t.TempDir()
	tmt := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, t.Context(), tmt, "../../cmd/tmt")
	buildPrivateFixture(t, t.Context(), filepath.Join(bin, "claude"), "../../test/fixtures/fakeagent")
	tmuxtest.TraceWrapper(t, bin)
	run := func(name string, body func(*testing.T, *restartWorld)) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			world, err := os.MkdirTemp("", "tmt-ae-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(world) })
			if world, err = filepath.EvalSymlinks(world); err != nil {
				t.Fatal(err)
			}
			body(t, newRestartWorldIn(t, world, tmt, bin))
		})
	}

	run("from the attached terminal and from a second viewer", func(t *testing.T, w *restartWorld) {
		first := w.startBuiltIn("worker")
		before := w.member("worker")
		w.answers(first, "one")
		w.say(first, "/quit")
		w.shows(first, "worker ended (exit code 0)")
		w.shows(first, endedQuestion)
		w.say(first, "r")
		w.resumed("worker", before, 2)
		w.answers(first, "two")

		// It ends while a second viewer watches. That viewer starts it again,
		// and the first terminal follows without a key.
		second := w.terminal()
		w.say(second, w.tmt+" attach worker")
		w.answers(second, "three")
		w.say(second, "/quit")
		w.shows(first, endedQuestion)
		w.shows(second, endedQuestion)
		w.say(second, "r")
		w.resumed("worker", before, 3)
		w.answers(second, "four")
		w.answers(first, "five")
	})
	run("after it ended while nobody watched", func(t *testing.T, w *restartWorld) {
		first := w.startBuiltIn("worker")
		before := w.member("worker")
		// Until the viewer has taken over the terminal, this key is a signal. A
		// line that the agent has read went through the viewer.
		w.answers(first, "one")
		w.server.Run("send-keys", "-t", first, "C-\\")
		w.shows(first, "Detached from worker; the member keeps running")
		_, _, agent := w.builtInProcesses()
		w.system("/bin/kill", "-TERM", agent)
		w.until("the program ended", func() bool { _, launcher, _ := w.builtInProcesses(); return launcher == "" })
		w.afresh(first, w.tmt+" attach worker")
		w.shows(first, endedQuestion)
		if strings.Contains(w.screen(first), "keeps running") {
			t.Fatalf("an ended member is said to run:\n%s", w.screen(first))
		}
		w.say(first, "")
		w.shows(first, "resume with: "+flavor.Binary+" resume -- worker")

		// The same in one command, from a pane of another host.
		w.afresh(first, w.tmt+" resume worker")
		w.resumed("worker", before, 2)
		w.answers(first, "again")
	})
	run("after a start that failed at once", func(t *testing.T, w *restartWorld) {
		first := w.startBuiltIn("worker")
		before := w.member("worker")
		w.mode("claude-die", true)
		w.say(first, "/quit")
		w.shows(first, "worker ended (exit code 0)")
		w.say(first, "r")
		// Whether resume or the view after it sees the end first decides the
		// words. Either names the exit status, and then the question is back.
		w.until("the failed start and the question", func() bool {
			_, after, failed := strings.Cut(w.screen(first), "(exit status 1)")
			if !failed {
				_, after, failed = strings.Cut(w.screen(first), "worker ended (exit code 1)")
			}
			return failed && strings.Contains(after, endedQuestion)
		})
		// The board offers New conversation on its row for this state (#9080).
		if state := w.member("worker").Session.Activity.State; state != "ended" {
			t.Fatalf("after a failed start the member is %q", state)
		}
		w.mode("claude-die", false)
		starts := len(w.starts())
		w.say(first, "r")
		w.resumed("worker", before, starts+1)
		w.answers(first, "back")
	})
	run("says where the member went when it moved away", func(t *testing.T, w *restartWorld) {
		// Once from a running agent and once from its open question.
		for _, quits := range []bool{false, true} {
			var first string
			if quits {
				first = w.terminal()
				w.say(first, w.tmt+" resume --host pty --move worker")
				w.until("worker is back in a built-in terminal", func() bool {
					member := w.member("worker")
					return member.RunningDriver == "claude" && member.Session.Activity.State == "idle" && strings.HasPrefix(member.Pane, "pty_")
				})
				w.say(first, "/quit")
				w.shows(first, endedQuestion)
			} else {
				first = w.startBuiltIn("worker")
			}
			second := w.terminal()
			w.say(second, w.tmt+" resume --move worker")
			w.idle("worker", "claude", second)
			w.shows(first, "worker is now in tmux pane "+second+". Go to it with: "+flavor.Binary+" focus -- worker")
			w.say(first, "echo prompt-$((40+2))")
			w.shows(first, "prompt-42")
			w.until("the old terminal closed", func() bool { supervisor, _, _ := w.builtInProcesses(); return supervisor == "" })
			if screen := w.screen(second); strings.Contains(screen, "did not close") {
				t.Fatalf("a closed terminal is said to be open:\n%s", screen)
			}
		}
	})
	run("says it also when it looked before the move", movesWhileTheViewerLooks)
	run("asks before a move loses a turn or a draft", movesAskFirst)
	run("asks before the built-in terminal opens", movesAskFirstIntoTheBuiltInHost)
	run("as a new conversation", func(t *testing.T, w *restartWorld) {
		first := w.startBuiltIn("worker")
		before := w.member("worker")
		w.say(first, "/quit")
		w.shows(first, endedQuestion)
		w.say(first, "n")
		w.until("a new conversation", func() bool {
			member := w.member("worker")
			return len(w.starts()) == 2 && member.RunningDriver == "claude" && member.Resume.Session != before.Resume.Session
		})
		if last := w.starts()[1]; last.Resumed || w.member("worker").Pane != before.Pane {
			t.Fatalf("started %+v in %s, want a fresh one in %s", last, w.member("worker").Pane, before.Pane)
		}
	})
	run("a suspended agent goes on, and a silent supervisor is named", func(t *testing.T, w *restartWorld) {
		first := w.startBuiltIn("worker")
		supervisor, _, agent := w.builtInProcesses()
		if agent == "" {
			t.Fatal("the agent's process was not found")
		}
		told := func() int {
			// The view that follows moves the message into the history.
			return strings.Count(w.server.Run("capture-pane", "-p", "-J", "-S", "-", "-t", first), "worker was suspended; it was continued")
		}
		// An agent answers Ctrl-Z with SIGTSTP to its group, or stops only
		// itself. It can happen again after a continue.
		for i, stop := range [][]string{{"-TSTP", "--", "-" + agent}, {"-STOP", "--", agent}, {"-TSTP", "--", "-" + agent}} {
			// The view must be there: one that opens later continues the agent
			// before anything is typed.
			w.answers(first, fmt.Sprintf("typed before %d", i))
			before := told()
			w.system("/bin/kill", stop...)
			w.say(first, fmt.Sprintf("typed while suspended %d", i))
			// Do not look for the suspended process: the view may already have
			// continued it. What it told the person stays.
			w.until("the person is told", func() bool { return told() == before+1 })
			w.until("the agent read it", func() bool { return w.prompts(fmt.Sprintf("typed while suspended %d", i)) == 1 })
		}
		// The key below detaches only a view that has taken over the terminal again.
		w.answers(first, "typed after")

		w.server.Run("send-keys", "-t", first, "C-\\")
		w.shows(first, "Detached from worker")
		w.system("/bin/kill", "-STOP", supervisor)
		defer w.system("/bin/kill", "-CONT", supervisor)
		w.afresh(first, w.tmt+" attach worker")
		w.shows(first, "its supervisor, process "+supervisor+", is busy or stopped")
		w.shows(first, flavor.Binary+" restart -- worker")
		// A start asks the person before it ends the terminal; outside any host,
		// resume asks the member's own terminal.
		w.afresh(first, "env -u TMUX -u TMUX_PANE "+w.tmt+" resume worker")
		w.shows(first, "End it and start worker again? [y/N]")
		w.say(first, "n")
		w.shows(first, "Nothing was ended")
		if len(w.starts()) != 1 {
			t.Fatalf("a refused start started something: %+v", w.starts())
		}
	})
}
