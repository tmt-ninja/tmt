//go:build darwin || linux

package run

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// endedWorld is a real board in a private terminal, with one built-in member
// whose fake agent it drives.
type endedWorld struct {
	t      *testing.T
	server *tmuxtest.Server
	tmt    string
	dir    string
	env    []string
}

type agentRecord struct {
	Kind, Session, Prompt string
	Resumed               bool
}

func (w *endedWorld) run(args ...string) {
	w.t.Helper()
	res, err := clitest.RunSpec(w.t.Context(), ports.ProcessSpec{Path: w.tmt, Args: args, Env: w.env, Dir: w.dir, Timeout: 30 * time.Second, MaxOut: 1 << 20})
	if err != nil || res.ExitCode != 0 {
		w.t.Fatalf("%q exit %d (%v): %s%s", args, res.ExitCode, err, res.Stdout, res.Stderr)
	}
}

func (w *endedWorld) records(kind string) (records []agentRecord) {
	raw, _ := os.ReadFile(filepath.Join(w.dir, "log.jsonl"))
	for line := range strings.Lines(string(raw)) {
		var record agentRecord
		if json.Unmarshal([]byte(line), &record) == nil && record.Kind == kind {
			records = append(records, record)
		}
	}
	return records
}

func (w *endedWorld) screen() string { return w.server.Run("capture-pane", "-p", "-t", "%1") }

func (w *endedWorld) until(what string, ready func() bool) {
	w.t.Helper()
	for end := time.Now().Add(30 * time.Second); !ready(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			w.t.Fatalf("not %s in time\nstarts %+v\nprompts %+v\n%s", what, w.records("start"), w.records("prompt"), w.screen())
		}
	}
}

func (w *endedWorld) shows(text string) {
	w.t.Helper()
	w.until("showing "+text, func() bool { return strings.Contains(w.screen(), text) })
}

func (w *endedWorld) key(name string) { w.server.Run("send-keys", "-t", "%1", name) }

func (w *endedWorld) say(text string) {
	w.server.Run("send-keys", "-t", "%1", "-l", text)
	w.key("Enter")
}

// answers proves that typing reaches the program that runs now.
func (w *endedWorld) answers(text string) {
	w.t.Helper()
	w.shows("● connected")
	w.say(text)
	w.until("typed "+text, func() bool {
		prompts := w.records("prompt")
		return len(prompts) > 0 && prompts[len(prompts)-1].Prompt == text
	})
}

// Quit the agent of a built-in member on the board and start it again in the
// same place: every key answers, and typing works at once afterwards (#8832).
func TestAnEndedMemberStartsAgainFromItsTerminalOnTheBoard(t *testing.T) {
	bin := t.TempDir()
	for name, pkg := range map[string]string{flavor.Binary: "../../../cmd/tmt", "tmt-ops": "../../../cmd/tmt-ops", "claude": "../../../test/fixtures/fakeagent"} {
		var flags []string
		if flavor.NativeCompatible {
			flags = []string{"-tags=nativecompat"}
		}
		if err := clitest.LinkBuild(t.Context(), filepath.Join(bin, name), pkg, flags...); err != nil {
			t.Fatal(err)
		}
	}
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	path, err := providerblock.Guard(bin + ":" + clitest.ToolPath)
	if err != nil {
		t.Fatal(err)
	}
	w := &endedWorld{t: t, server: tmuxtest.Start(t), tmt: filepath.Join(bin, flavor.Binary), dir: world}
	w.env = clitest.RequireEnvironment(t, append(tmuxtest.GuardEnv(), "HOME="+world, flavor.EnvHome+"="+root.Dir, "PATH="+path,
		"TMT_EXECUTABLE="+w.tmt, "CLAUDE_CONFIG_DIR="+filepath.Join(world, "claude"), "XDG_CACHE_HOME="+filepath.Join(world, "cache"),
		"TMT_FAKE_AGENT="+world, "SHELL=/bin/sh"))
	w.run("run", "--save", "--host", "pty", "worker", "claude")
	t.Cleanup(func() { w.run("rm", "worker", "--force") })
	w.run("ops", "squad", "init", "product")
	w.run("ops", "squad", "add", "worker", "--squad", "product")
	args := []string{"new-window", "-d", "-c", world}
	for _, entry := range w.env {
		args = append(args, "-e", entry)
	}
	w.server.Run(append(args, w.tmt+" ops ui")...)
	w.server.Run("resize-window", "-t", "%1", "-x", "100", "-y", "36")
	w.until("open", func() bool {
		if strings.Contains(w.screen(), "Later") {
			w.key("Escape")
		}
		return strings.Contains(w.screen(), "SQUAD / AGENT") && !strings.Contains(w.screen(), "Later")
	})
	w.key("Down")
	w.key("Right")
	w.shows("─ worker")
	w.key("Down")
	w.key("z")
	w.answers("hello")
	session := w.records("start")[0].Session

	// Typing straight after z arrives, once, however often it is opened.
	for _, text := range []string{"one", "two", "three", "four"} {
		w.key("C-g")
		w.shows("SQUAD / AGENT")
		w.server.Run("send-keys", "-t", "%1", "-l", "z")
		w.say(text)
		w.until("typed "+text, func() bool {
			prompts := w.records("prompt")
			return len(prompts) > 0 && prompts[len(prompts)-1].Prompt == text
		})
	}

	w.say("/quit")
	w.shows("Agent ended")
	w.key("Enter")
	w.until("resumed", func() bool { return len(w.records("start")) == 2 })
	if again := w.records("start")[1]; again.Session != session || !again.Resumed {
		t.Fatalf("resumed %+v, want session %s", again, session)
	}
	w.answers("again")

	// A start from elsewhere comes to the same open view.
	w.say("/quit")
	w.shows("Agent ended")
	w.run("resume", "--host", "pty", "--", "worker")
	w.until("resumed elsewhere", func() bool { return len(w.records("start")) == 3 })
	w.answers("elsewhere")

	w.say("/quit")
	w.shows("Agent ended")
	w.key("s")
	w.shows("○ shell")
	w.say("echo in-$((40+2)); exit 3")
	w.shows("in-42")
	w.shows("ended (exit 3)")
	w.key("n")
	w.until("started fresh", func() bool { return len(w.records("start")) == 4 })
	if fresh := w.records("start")[3]; fresh.Session == session || fresh.Resumed {
		t.Fatalf("a new conversation started %+v", fresh)
	}
	w.answers("fresh")
}
