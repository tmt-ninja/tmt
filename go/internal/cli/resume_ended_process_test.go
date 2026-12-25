//go:build darwin || linux

package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

var (
	namedCommand = regexp.MustCompile(`(?m)(?:with|run|there): (\S.*?)\s*$`)
	namedOption  = regexp.MustCompile(`--(?:retry|move|forget)\b`)
)

// named is the one next command of the last message in a text. A person types
// it as it stands, so the options that nobody needs must not be in the text.
func (w *restartWorld) named(text string) string {
	w.t.Helper()
	found := namedCommand.FindAllStringSubmatch(text, -1)
	if len(found) == 0 || namedOption.MatchString(text) {
		w.t.Fatalf("no command, or an option that nobody needs, in:\n%s", text)
	}
	// The world's binary has the released name.
	return strings.TrimPrefix(found[len(found)-1][1], flavor.Binary+" ")
}

// quit ends the member's agent and leaves its pane open.
func (w *restartWorld) quit(name, pane string) {
	w.t.Helper()
	w.say(pane, "/quit")
	w.until(name+" ended", func() bool { return w.member(name).RunningDriver == "" })
}

// runsIn checks that the member runs once more, in the given pane.
func (w *restartWorld) runsIn(name, pane string, starts int) fakeAgentRecord {
	w.t.Helper()
	w.until(name+" runs in "+pane, func() bool {
		member := w.member(name)
		return len(w.starts()) >= starts && member.Pane == pane && member.RunningDriver == "claude" && member.Session.Activity.State == "idle"
	})
	if got := w.starts(); len(got) != starts {
		w.t.Fatalf("starts = %+v, want %d", got, starts)
	}
	return w.starts()[starts-1]
}

// agentOf is the claude process below a pane. How many shells and launchers
// stand between them depends on the system's shell.
func (w *restartWorld) agentOf(pane string) string {
	w.t.Helper()
	table := w.system("/bin/ps", "-Aww", "-o", "pid=,ppid=,comm=")
	below := []string{strings.TrimSpace(w.server.Run("display-message", "-p", "-t", pane, "#{pane_pid}"))}
	for len(below) > 0 {
		parent := below[0]
		below = below[1:]
		for line := range strings.Lines(table) {
			fields := strings.Fields(line)
			if len(fields) < 3 || fields[1] != parent {
				continue
			}
			if filepath.Base(fields[2]) == "claude" {
				return fields[0]
			}
			below = append(below, fields[0])
		}
	}
	w.t.Fatal("the agent's process was not found")
	return ""
}

// detached runs the CLI without a terminal or a host, as a script does.
func (w *restartWorld) detached(args ...string) (status int, stderr string) {
	w.t.Helper()
	res, err := clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: w.tmt, Args: args, Env: w.env, Dir: w.dir, Timeout: 30 * time.Second, MaxOut: 1 << 20})
	if err != nil {
		w.t.Fatal(err)
	}
	return res.ExitCode, string(res.Stderr)
}

func TestAPlainResumeStartsAnEndedMember(t *testing.T) {
	// Built-in terminals are Unix sockets under the root; keep their path short.
	t.Setenv("TMPDIR", "/tmp")
	bin := t.TempDir()
	tmt := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, t.Context(), tmt, "../../cmd/tmt")
	for _, name := range []string{"claude", "codex"} {
		buildPrivateFixture(t, t.Context(), filepath.Join(bin, name), "../../test/fixtures/fakeagent")
	}
	tmuxtest.TraceWrapper(t, bin)
	run := func(name string, body func(*testing.T, *restartWorld)) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			world, err := os.MkdirTemp("/tmp", "tmt-re-")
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

	// #9137: a start on a locked store leaves the member's pane open with a
	// shell and records no agent.
	forget := func(t *testing.T, w *restartWorld) {
		if _, err := w.database().ExecContext(w.ctx, `UPDATE bindings SET runtime_state='unknown', runtime_pid=NULL,
			runtime_start_identity=NULL, observed_provider_session_id=NULL, launch_owner_pid=NULL,
			launch_owner_start_identity=NULL, last_transition=NULL`); err != nil {
			t.Fatal(err)
		}
	}
	run("in another pane when no agent was recorded", func(t *testing.T, w *restartWorld) {
		first := w.start("worker", "claude")
		session := w.starts()[0].Session
		w.quit("worker", first)
		w.backAtShell(first)
		// Some systems open each pane with a shell in a shell.
		w.say(first, "clear; /bin/sh -c 'echo nested; exec /bin/sh'")
		w.shows(first, "nested\n")
		forget(t, w)
		second := w.terminal()
		w.say(second, "clear; "+w.tmt+" resume -- worker; echo status $?")
		w.until("answered", func() bool { return len(w.starts()) > 1 || endStatus.MatchString(w.screen(second)) })
		if screen := w.screen(second); endStatus.MatchString(screen) {
			t.Fatalf("the member did not start:\n%s", screen)
		}
		if again := w.runsIn("worker", second, 2); again.Session != session {
			t.Errorf("started %s, want its own conversation %s", again.Session, session)
		}
	})
	run("not beside another program until it ends", func(t *testing.T, w *restartWorld) {
		first := w.start("worker", "claude")
		w.quit("worker", first)
		w.backAtShell(first)
		forget(t, w)
		w.say(first, "sleep 300 &")
		second := w.terminal()
		w.say(second, "clear; "+w.tmt+" resume worker; echo status $?")
		w.until("answered", func() bool { return endStatus.MatchString(w.screen(second)) })
		screen := w.screen(second)
		w.say(first, "kill %1")
		if !strings.Contains(screen, "status 1") || !strings.Contains(screen, "sleep (process ") || len(w.starts()) != 1 {
			t.Fatalf("not refused with the program that runs there:\n%s", screen)
		}
		w.say(second, "clear; "+w.tmt+" resume worker")
		w.runsIn("worker", second, 2)
	})
	run("not beside an agent that was not recorded", func(t *testing.T, w *restartWorld) {
		w.start("worker", "claude")
		forget(t, w)
		second := w.terminal()
		w.say(second, "clear; "+w.tmt+" resume worker; echo status $?")
		w.until("answered", func() bool { return endStatus.MatchString(w.screen(second)) })
		if screen := w.screen(second); strings.Contains(screen, "status 0") || !strings.Contains(screen, "No new agent was launched") {
			t.Errorf("not refused:\n%s", screen)
		}
		if got := w.starts(); len(got) != 1 {
			t.Fatalf("starts = %+v", got)
		}
	})

	// #8902: a failed start marked the conversation, resume then asked for
	// --retry, that for --move, and that again for --retry.
	run("in another pane after failed starts", func(t *testing.T, w *restartWorld) {
		first := w.start("worker", "claude")
		session := w.starts()[0].Session
		w.quit("worker", first)
		w.mode("claude-die", true)
		second, third := w.terminal(), w.terminal()
		for i, pane := range []string{second, second, third} {
			// The number tells this answer from the last one in the same pane.
			w.say(pane, fmt.Sprintf("clear; %s resume worker; echo start %d status $?", w.tmt, i))
			w.shows(pane, fmt.Sprintf("start %d status 1", i))
			w.shows(pane, "worker did not start: claude ended with exit status 1")
			if len(w.starts()) != i+2 {
				t.Fatalf("starts = %+v", w.starts())
			}
		}
		command := w.named(w.screen(third))
		w.mode("claude-die", false)
		w.say(second, w.tmt+" "+command)
		if last := w.runsIn("worker", second, 5); !last.Resumed || last.Session != session {
			t.Fatalf("not the same conversation: %+v, want %s", last, session)
		}
		w.quit("worker", second)
	})
	run("never beside a running or suspended one", func(t *testing.T, w *restartWorld) {
		first := w.start("worker", "claude")
		other := w.terminal()
		// The attached client passes on what is typed into its pane.
		t.Cleanup(func() { w.server.Run("detach-client", "-s", "t") })
		// Outside tmux the way to the pane is an attached client.
		w.say(other, "unset TMUX TMUX_PANE; "+w.tmt+" resume worker; echo status $?")
		w.shows(other, "worker is already running in tmux pane "+first)
		w.shows(other, "status 5")
		w.say(other, w.named(w.screen(other)))
		w.until("a client shows the member", func() bool { return w.server.Run("list-clients", "-F", "#{pane_id}") == first+"\n" })

		here := w.terminal()
		w.server.Run("select-window", "-t", here)
		refused := func(text string) {
			w.say(here, "clear; "+w.tmt+" resume worker; echo status $?")
			w.shows(here, text)
			w.shows(here, "status 5")
			w.say(here, w.tmt+" "+w.named(w.screen(here)))
			w.until("the member's pane is in front", func() bool { return w.server.Run("list-clients", "-F", "#{pane_id}") == first+"\n" })
			w.server.Run("select-window", "-t", here)
		}
		refused("worker is already running")
		agent := w.agentOf(first)
		w.system("/bin/kill", "-STOP", agent)
		w.until("the agent is suspended", func() bool {
			return strings.HasPrefix(w.system("/bin/ps", "-o", "stat=", "-p", agent), "T")
		})
		// The shell never got its terminal back, so nobody would read fg.
		w.say(here, "clear; "+w.tmt+" resume worker; echo status $?")
		w.shows(here, flavor.Binary+" restart -- worker")
		w.shows(here, "status 5")
		held := func() bool { return strings.Contains(w.run(0, "ls", "worker", "--json"), `"holdsTerminal":true`) }
		if !held() {
			t.Fatalf("a signal from outside: %s", w.run(0, "ls", "worker", "--json"))
		}
		w.system("/bin/kill", "-CONT", agent)
		w.server.Run("send-keys", "-t", first, "C-z")
		w.until("the agent is suspended in its pane", func() bool {
			return strings.HasPrefix(w.system("/bin/ps", "-o", "stat=", "-p", agent), "T")
		})
		w.until("the shell has the terminal", func() bool { return !held() })
		refused("type fg there")
		w.server.Run("send-keys", "-t", first, "-l", "fg")
		w.server.Run("send-keys", "-t", first, "Enter")
		w.until("the agent goes on", func() bool {
			return !strings.HasPrefix(w.system("/bin/ps", "-o", "stat=", "-p", agent), "T")
		})
		if len(w.starts()) != 1 {
			t.Fatalf("a second agent was started: %+v", w.starts())
		}
	})
	run("once when two panes ask together", func(t *testing.T, w *restartWorld) {
		first := w.start("worker", "claude")
		w.quit("worker", first)
		second := w.terminal()
		for _, pane := range []string{first, second} {
			w.server.Run("send-keys", "-t", pane, "-l", "clear; "+w.tmt+" resume worker; echo status $?")
		}
		w.server.Run("send-keys", "-t", first, "Enter", ";", "send-keys", "-t", second, "Enter")
		w.until("one of them is refused", func() bool {
			return strings.Contains(w.screen(first)+w.screen(second), "status 5")
		})
		w.until("the other one runs", func() bool { return w.member("worker").Session.Activity.State == "idle" })
		if len(w.starts()) != 2 {
			t.Fatalf("starts = %+v", w.starts())
		}
	})
	run("not when the old pane starts it in the gap", raceBesideTheOldPane(""))
	run("not with another driver when the old pane starts it in the gap", raceBesideTheOldPane(" --driver codex"))
	run("not when another pane takes it in the gap", raceInTheOldPane(""))
	run("not with another driver when another pane takes it in the gap", raceInTheOldPane(" --driver codex"))
	run("never stops the one that came first", raceNeverStops)
	run("as a new conversation only when the old one is gone", func(t *testing.T, w *restartWorld) {
		first := w.start("worker", "claude")
		session := w.starts()[0].Session
		w.quit("worker", first)
		// A failed start marks the conversation. The member stays in this open pane.
		w.mode("claude-die", true)
		w.say(first, "clear; "+w.tmt+" resume worker; echo status $?")
		w.shows(first, "status 1")
		w.mode("claude-die", false)
		transcript := filepath.Join(w.dir, "claude", "projects", "fake", session+".jsonl")
		if err := os.Remove(transcript); err != nil {
			t.Fatal(err)
		}
		second := w.terminal()
		w.say(second, "clear; "+w.tmt+" resume worker; echo status $?")
		w.shows(second, "claude no longer has its conversation "+session)
		w.shows(second, "To start a new conversation from its notes")
		w.shows(second, "status 1")
		w.say(second, w.tmt+" "+w.named(w.screen(second)))
		if last := w.runsIn("worker", second, 3); last.Resumed || last.Session == session {
			t.Fatalf("not a new conversation: %+v", last)
		}
	})
	// QA N33: the answer was "started worker on host pty", exit 0.
	run("on the built-in host, and says when it did not start", func(t *testing.T, w *restartWorld) {
		w.start("worker", "claude")
		session := w.starts()[0].Session
		w.endBuiltInLater()
		w.mode("claude-die", true)
		status, text := w.detached("resume", "worker", "--move", "--host", "pty")
		if status != 1 || !strings.Contains(text, "worker did not start (exit status 1)") || strings.Contains(text, "started worker") {
			t.Fatalf("a failed move answers %d: %s", status, text)
		}
		command := strings.Fields(w.named(text))
		w.mode("claude-die", false)
		if status, text = w.detached(command...); status != 0 || !strings.Contains(text, "started worker on host pty") {
			t.Fatalf("%q answers %d: %s", command, status, text)
		}
		starts := w.starts()
		if last := starts[len(starts)-1]; len(starts) != 3 || !last.Resumed || last.Session != session {
			t.Fatalf("starts = %+v", starts)
		}
		if status, text = w.detached("resume", "worker"); status != 5 || !strings.Contains(text, "worker is already running in pty") ||
			w.named(text) != "attach -- worker" || len(w.starts()) != 3 {
			t.Fatalf("a running member answers %d: %s", status, text)
		}
	})
}
