//go:build darwin || linux

package cli

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// newBuiltInWorld is a private world with one saved member on the built-in
// host, whose fake agent runs. Everything that starts from it ends with the test.
func newBuiltInWorld(t *testing.T, name string) *restartWorld {
	t.Helper()
	tmt := filepath.Join(t.TempDir(), flavor.Binary)
	buildPrivateFixture(t, t.Context(), tmt, "../../cmd/tmt")
	return newBuiltInWorldOf(t, name, tmt)
}

// keepPathInLoginShells gives the world's login shells its own PATH. The start
// files of a computer may put their folders first, as macOS does with Homebrew's,
// and a provider named there would then be the person's real one.
func (w *restartWorld) keepPathInLoginShells() {
	w.t.Helper()
	profile := "PATH=" + core.CommandWord(w.path) + "; export PATH\n"
	if err := os.WriteFile(filepath.Join(w.dir, ".profile"), []byte(profile), 0o600); err != nil {
		w.t.Fatal(err)
	}
	got, err := clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-lc", `printf %s "$PATH"`},
		Env: w.env, Dir: w.dir, Timeout: 10 * time.Second, MaxOut: 64 << 10})
	if err != nil || got.ExitCode != 0 || string(got.Stdout) != w.path {
		w.t.Fatalf("a login shell looks for programs in %q, want %q: %v", got.Stdout, w.path, err)
	}
}

// newBuiltInWorldOf starts the member with its own link to the program built.
func newBuiltInWorldOf(t *testing.T, name, built string) *restartWorld {
	t.Helper()
	dir, err := os.MkdirTemp("", "tmt-end-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	bin, world := filepath.Join(dir, "bin"), filepath.Join(dir, "w")
	for _, each := range []string{bin, world} {
		if err := os.Mkdir(each, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	tmt := filepath.Join(bin, flavor.Binary)
	if err := os.Link(built, tmt); err != nil {
		t.Fatal(err)
	}
	buildPrivateFixture(t, t.Context(), filepath.Join(bin, "tmt-ops"), "../../cmd/tmt-ops")
	buildPrivateFixture(t, t.Context(), filepath.Join(bin, "claude"), "../../test/fixtures/fakeagent")
	w := newRestartWorldIn(t, world, tmt, bin)
	w.env = append(w.env, "SHELL=/bin/sh", "TERM=xterm-256color")
	w.keepPathInLoginShells()
	w.run(0, "run", "--save", "--host", "pty", name, "claude")
	t.Cleanup(func() {
		// The test's own context has ended by now.
		w.ctx = context.WithoutCancel(w.ctx)
		// Only this test's own programs may get a signal.
		if !filepath.IsAbs(dir) || filepath.Dir(dir) != filepath.Clean(os.TempDir()) || !strings.HasPrefix(filepath.Base(dir), "tmt-end-") || bin != filepath.Join(dir, "bin") {
			t.Fatalf("no signal sent: %q is not this test's own directory (%q)", bin, dir)
		}
		// The member's terminal outlives every client. Whatever state the test
		// left it in, end what runs from this test's own directory: the agent
		// first. Hooks and their writes end by themselves; a signal would leave
		// a write's log behind.
		w.until("ended", func() bool {
			table, err := clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: "/bin/ps", Args: []string{"-A", "-ww", "-o", "pid=,args="}, Env: w.env, Dir: world, Timeout: 5 * time.Second, MaxOut: 8 << 20})
			if err != nil || table.ExitCode != 0 {
				return false
			}
			var agents, rest []string
			writing := false
			for line := range strings.Lines(string(table.Stdout)) {
				id, args, _ := strings.Cut(strings.TrimSpace(line), " ")
				pid, err := strconv.Atoi(id)
				fields := strings.Fields(args)
				if err != nil || pid <= 1 || len(fields) == 0 || !strings.HasPrefix(fields[0], bin+"/") {
					continue
				}
				switch {
				case fields[0] == filepath.Join(bin, "claude"):
					agents = append(agents, id)
				case len(fields) > 1 && strings.HasPrefix(fields[1], "__") && fields[1] != "__pty-serve":
					writing = true
				default:
					rest = append(rest, id)
				}
			}
			end := agents
			if len(agents) == 0 && !writing {
				end = rest
			}
			for _, id := range end {
				_, _ = clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: "/bin/kill", Args: []string{"-TERM", id}, Env: w.env, Dir: world, Timeout: 5 * time.Second, MaxOut: 1 << 10})
			}
			return len(agents)+len(rest) == 0 && !writing
		})
	})
	return w
}

// Quit the agent of a built-in member on the board and start it again in the
// same view: every choice acts, the view follows, and typing arrives (#8832).
func TestAnEndedMemberStartsAgainFromItsViewOnTheBoard(t *testing.T) {
	w := newBuiltInWorld(t, "worker")
	tmt, world := w.tmt, w.dir
	w.run(0, "ops", "squad", "init", "product")
	w.run(0, "ops", "squad", "add", "worker", "--squad", "product")

	args := []string{"new-window", "-d", "-P", "-F", "#{pane_id}", "-c", world}
	for _, entry := range w.env {
		args = append(args, "-e", entry)
	}
	board := strings.TrimSpace(w.server.Run(append(args, tmt+" ops ui")...))
	t.Cleanup(func() { w.server.Run("kill-pane", "-t", board) })
	w.server.Run("resize-window", "-t", board, "-x", "100", "-y", "36")
	key := func(names ...string) { w.server.Run(append([]string{"send-keys", "-t", board}, names...)...) }
	screen := func() string { return w.server.Run("capture-pane", "-p", "-t", board) }
	shows := func(text string) {
		t.Helper()
		w.until("showing "+text, func() bool { return strings.Contains(screen(), text) })
	}
	// answers proves that typed text reaches the program that runs now.
	answers := func(text string) {
		t.Helper()
		w.say(board, text)
		w.until("typed "+text, func() bool {
			records := w.records()
			last := records[len(records)-1]
			return last.Kind == "stop" && len(records) > 1 && records[len(records)-2].Prompt == text ||
				last.Kind == "prompt" && last.Prompt == text
		})
	}
	started := func(count int) fakeAgentRecord {
		t.Helper()
		w.until("started", func() bool { return len(w.starts()) == count })
		return w.starts()[count-1]
	}
	// A choice straight after typing counts as typing: read first.
	pause := func() { time.Sleep(700 * time.Millisecond) }
	// The header says that it ended and the choices are there; how the end is
	// worded depends on which side the board hears it from first.
	ended := func() {
		t.Helper()
		shows("○ ended")
		shows("⏎ Resume")
		pause()
	}
	quit := func() {
		t.Helper()
		w.say(board, "/quit")
		ended()
	}

	// A first board asks once for the way back from a pane; the question comes
	// after the list and would take these keys.
	shows("Return to board")
	key("Escape")
	w.until("open", func() bool {
		seen := screen()
		return strings.Contains(seen, "SQUAD / AGENT") && !strings.Contains(seen, "Return to board")
	})
	key("Down")
	key("Right")
	shows("─ worker")
	key("Down")
	key("z")
	shows("● connected")
	answers("hello")
	first := started(1)

	// Typing straight after z arrives, once, however often it is opened.
	for _, text := range []string{"one", "two", "three", "four"} {
		key("C-g")
		shows("SQUAD / AGENT")
		key("z")
		answers(text)
	}

	quit()
	key("x")
	shows("Not sent")
	pause()
	key("Enter")
	if again := started(2); again.Session != first.Session || !again.Resumed {
		t.Fatalf("resumed %+v, want session %s", again, first.Session)
	}
	shows("● connected")
	answers("again")

	// A start from elsewhere comes to the same open view.
	quit()
	w.run(0, "resume", "--host", "pty", "--", "worker")
	started(3)
	shows("● connected")
	answers("elsewhere")

	quit()
	key("s")
	shows("○ shell")
	w.say(board, "echo in-$((40+2)); exit 3")
	shows("in-42")
	ended()
	key("n")
	if fresh := started(4); fresh.Session == first.Session || fresh.Resumed {
		t.Fatalf("a new conversation started %+v", fresh)
	}
	shows("● connected")
	answers("fresh")
}
