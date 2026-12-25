//go:build darwin || linux

package cli

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

type givenStart struct {
	Name, Folder string
	Args         []string
}

// given are the words that every fake agent got, in order.
func (w *restartWorld) given() (starts []givenStart) {
	raw, _ := os.ReadFile(filepath.Join(w.dir, "given.jsonl"))
	for line := range strings.Lines(string(raw)) {
		var start givenStart
		if json.Unmarshal([]byte(line), &start) == nil {
			starts = append(starts, start)
		}
	}
	return starts
}

// gave checks the words of the last start.
func (w *restartWorld) gave(starts int, tool string, words ...string) {
	w.t.Helper()
	given := w.given()
	if len(given) != starts {
		w.t.Fatalf("%d starts, want %d: %+v", len(given), starts, given)
	}
	last := given[starts-1]
	for at := range last.Args {
		if last.Name == tool && len(words) > 0 && len(last.Args)-at >= len(words) && slices.Equal(last.Args[at:at+len(words)], words) {
			return
		}
	}
	w.t.Fatalf("start %d is not %s with %q: %+v", starts, tool, words, last)
}

// gaveNone checks that the last start has none of these options.
func (w *restartWorld) gaveNone(starts int, options ...string) {
	w.t.Helper()
	given := w.given()
	if len(given) != starts || slices.ContainsFunc(given[starts-1].Args, func(word string) bool { return slices.Contains(options, word) }) {
		w.t.Fatalf("start %d of %d has one of %q: %+v", starts, len(given), options, given)
	}
}

// saveTeam waits for the first save that TMT makes by itself, and for one under way.
func (w *restartWorld) saveTeam() {
	w.t.Helper()
	w.until("the workspace is saved", func() bool {
		status, said := w.detached("workspace", "save", "team", "--socket", w.server.Socket)
		if status != 0 && !strings.Contains(said, "publication is busy") && !strings.Contains(said, "snapshot was not found") {
			w.t.Fatalf("save = %d: %s", status, said)
		}
		return status == 0
	})
}

// begin types a run in a new shell and waits for the agent.
func (w *restartWorld) begin(name, tool, words string) string {
	w.t.Helper()
	pane := w.terminal()
	starts := len(w.given())
	w.say(pane, w.tmt+" run --save "+name+" "+tool+" "+words)
	w.until(name+" started", func() bool { return len(w.given()) == starts+1 })
	w.idle(name, tool, pane)
	return pane
}

// idle waits for the member's agent in a pane.
func (w *restartWorld) idle(name, tool, pane string) {
	w.t.Helper()
	if tool != "claude" {
		w.say(pane, "hello") // Only Claude says that it is idle before its first turn.
	}
	var member listedMember
	defer func() {
		if w.t.Failed() {
			w.t.Logf("%s is %+v", name, member)
		}
	}()
	w.until(name+" idle", func() bool {
		member = w.member(name)
		return member.Pane == pane && member.RunningDriver == tool && member.Session.Activity.State == "idle"
	})
}

// done checks a restart that a script asked for.
func (w *restartWorld) done(member listedMember) {
	w.t.Helper()
	if member.Operation == nil || member.Operation.State != "done" {
		w.t.Fatalf("operation %+v of %+v\n%s", member.Operation, member, w.screens())
	}
}

func TestAMemberKeepsItsStartOptions(t *testing.T) {
	bin := t.TempDir()
	tmt := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, t.Context(), tmt, "../../cmd/tmt")
	for _, name := range []string{"claude", "codex", "agy", "pi"} {
		buildPrivateFixture(t, t.Context(), filepath.Join(bin, name), "../../test/fixtures/fakeagent")
	}
	tmuxtest.TraceWrapper(t, bin)
	run := func(name string, body func(*testing.T, *restartWorld)) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			world, err := os.MkdirTemp("", "tmt-so-")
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
	plan := []string{"--permission-mode", "plan", "--allowedTools", "Read", "Bash(ls:*)", "--strict-mcp-config"}

	run("claude at a restart, a resume and a move", func(t *testing.T, w *restartWorld) {
		first := w.begin("worker", "claude", "--permission-mode plan --allowedTools Read 'Bash(ls:*)' --strict-mcp-config")
		w.gave(1, "claude", plan...)
		w.done(w.restart("worker"))
		w.gave(2, "claude", plan...)
		w.done(w.restart("worker", "--effort", "high"))
		w.gave(3, "claude", plan...)
		w.done(w.restart("worker", "--new"))
		w.gave(4, "claude", plan...)

		w.quit("worker", first)
		w.backAtShell(first)
		w.afresh(first, w.tmt+" resume worker")
		w.idle("worker", "claude", first)
		w.gave(5, "claude", plan...)
		second := w.terminal()
		w.say(second, w.tmt+" resume --move worker")
		w.idle("worker", "claude", second)
		w.gave(6, "claude", plan...)
		w.quit("worker", second)
		w.backAtShell(second)
		w.afresh(second, w.tmt+" resume --new worker")
		w.idle("worker", "claude", second)
		w.gave(7, "claude", plan...)
		w.quit("worker", second)
		w.backAtShell(second)
		w.afresh(second, w.tmt+" run worker")
		w.idle("worker", "claude", second)
		w.gave(8, "claude", plan...)
	})
	run("a member without options gets none", func(t *testing.T, w *restartWorld) {
		pane := w.begin("worker", "claude", "")
		w.done(w.restart("worker"))
		w.quit("worker", pane)
		w.backAtShell(pane)
		w.afresh(pane, w.tmt+" resume worker")
		w.idle("worker", "claude", pane)
		w.gaveNone(3, "--permission-mode", "--allowedTools", "--dangerously-skip-permissions", "--add-dir")
	})
	run("codex, and each tool its own", func(t *testing.T, w *restartWorld) {
		pane := w.begin("worker", "codex", "-s read-only -a untrusted")
		w.done(w.restart("worker"))
		w.gave(2, "codex", "-s", "read-only", "-a", "untrusted")
		w.idle("worker", "codex", pane)

		// Claude has no such options, so a script gets the command for a person.
		refused := w.run(5, "restart", "--driver", "claude", "--json", "--", "worker")
		if !strings.Contains(refused, "START_OPTIONS_MISSING") || !strings.Contains(refused, "without these options: -s, -a.") || strings.Contains(refused, "read-only") ||
			!strings.Contains(refused, "restart --accept-missing-options --driver claude -- worker") {
			t.Fatalf("refused with %s", refused)
		}
		if member := w.member("worker"); member.RunningDriver != "codex" || len(w.ended()) != 1 || len(w.given()) != 2 {
			t.Fatalf("something was stopped: %+v, ended %+v", member, w.ended())
		}
		person := w.terminal()
		w.say(person, w.tmt+" restart --accept-missing-options --driver claude -- worker")
		w.until("claude started", func() bool { return len(w.given()) == 3 })
		w.done(w.settled("worker", "done", "failed"))
		w.gaveNone(3, "-s", "-a", "read-only", "untrusted")
		w.done(w.restart("worker", "--driver", "codex"))
		w.gave(4, "codex", "-s", "read-only", "-a", "untrusted")
	})
	for tool, words := range map[string][]string{"agy": {"--mode", "plan", "--sandbox"}, "pi": {"--tools", "read,grep", "--no-skills"}} {
		run(tool+" at a restart and a resume", func(t *testing.T, w *restartWorld) {
			pane := w.begin("worker", tool, strings.Join(words, " "))
			w.done(w.restart("worker"))
			w.gave(2, tool, words...)
			w.idle("worker", tool, pane)
			w.quit("worker", pane)
			w.backAtShell(pane)
			w.afresh(pane, w.tmt+" resume worker")
			w.until("the resume", func() bool { return len(w.given()) == 3 })
			w.idle("worker", tool, pane)
			w.gave(3, tool, words...)
		})
	}
	run("an option whose value is not kept", func(t *testing.T, w *restartWorld) {
		const value = "value-that-stays-out-of-the-store"
		pane := w.begin("worker", "claude", "--permission-mode plan --append-system-prompt "+value)
		refused := w.run(5, "restart", "--json", "--", "worker")
		if !strings.Contains(refused, "--append-system-prompt") || strings.Contains(refused, value) || len(w.ended()) != 0 {
			t.Fatalf("refused with %s, ended %+v", refused, w.ended())
		}
		files, err := filepath.Glob(w.root.Database + "*")
		if err != nil || len(files) == 0 {
			t.Fatal(files, err)
		}
		for _, path := range files {
			if raw, err := os.ReadFile(path); err == nil && strings.Contains(string(raw), value) {
				t.Fatalf("%s holds the value", path)
			}
		}
		// Enter is no answer; a yes also counts for the next start.
		person := w.terminal()
		w.say(person, w.tmt+" restart worker")
		w.shows(person, "Start it like this? [y/n]")
		w.say(person, "")
		w.shows(person, "Type y or n, then Enter. [y/n]")
		w.say(person, "n")
		w.shows(person, "was not started, and nothing was stopped")
		if len(w.given()) != 1 {
			t.Fatalf("started without an answer: %+v", w.given())
		}
		w.afresh(person, w.tmt+" restart worker")
		w.shows(person, "Start it like this? [y/n]")
		w.say(person, "y")
		w.until("the restart", func() bool { return len(w.given()) == 2 })
		w.done(w.settled("worker", "done", "failed"))
		w.gave(2, "claude", "--permission-mode", "plan")
		w.done(w.restart("worker"))
		w.gave(3, "claude", "--permission-mode", "plan")
		w.idle("worker", "claude", pane)

		// The same option can have another value in a new start, so its yes ends.
		w.quit("worker", pane)
		w.backAtShell(pane)
		w.afresh(pane, w.tmt+" run worker claude --permission-mode plan --append-system-prompt another")
		w.until("the typed start", func() bool { return len(w.given()) == 4 })
		w.idle("worker", "claude", pane)
		if refused := w.run(5, "restart", "--json", "--", "worker"); !strings.Contains(refused, "--append-system-prompt") || len(w.given()) != 4 {
			t.Fatalf("refused with %s", refused)
		}
	})
	run("what happens during the question", func(t *testing.T, w *restartWorld) {
		pane := w.begin("worker", "claude", "--append-system-prompt one")
		w.quit("worker", pane)
		w.backAtShell(pane)
		asks := func() {
			t.Helper()
			w.afresh(pane, w.tmt+" run worker")
			w.shows(pane, "Start it like this? [y/n]")
		}
		nothing := func(told string) {
			t.Helper()
			w.say(pane, "y")
			w.shows(pane, told)
			w.backAtShell(pane)
			var agreed int
			if err := w.database().QueryRowContext(w.ctx, "SELECT count(*) FROM identity_start_options WHERE agreed IS NOT NULL").Scan(&agreed); err != nil {
				t.Fatal(err)
			}
			if agreed != 0 || len(w.given()) != 1 {
				t.Fatalf("%d agreements are stored; started: %+v", agreed, w.given())
			}
		}
		asks()
		// What a stop, unbind or removal does to a start that has no agent yet.
		marks, err := filepath.Glob(filepath.Join(w.root.Dir, "starting", "*"))
		if err != nil || len(marks) != 1 {
			t.Fatalf("marks of the start: %v, %v", marks, err)
		}
		if err := os.Remove(marks[0]); err != nil {
			t.Fatal(err)
		}
		nothing("This member was stopped, unbound")

		// Another start's record that comes in between was not what the person saw.
		asks()
		if _, err := w.database().ExecContext(w.ctx, `UPDATE identity_start_options SET options='{"names":["--settings"]}'`); err != nil {
			t.Fatal(err)
		}
		nothing("its start options changed")

		// A yes that was typed before the question answers nothing.
		gate := filepath.Join(w.dir, "asks")
		w.afresh(pane, `echo wai""ting; until test -e '`+gate+`'; do sleep 0.05; done; `+w.tmt+" run worker")
		w.shows(pane, "waiting")
		w.say(pane, "y")
		w.shows(pane, "waiting\ny")
		if err := os.WriteFile(gate, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		w.shows(pane, "Start it like this? [y/n]")
		w.say(pane, "n")
		w.shows(pane, "was not started, and nothing was stopped")
		w.backAtShell(pane)
		if len(w.given()) != 1 {
			t.Fatalf("an early yes started it: %+v", w.given())
		}
		asks()
		w.say(pane, "y")
		w.idle("worker", "claude", pane)
	})
	run("only a person changes them", func(t *testing.T, w *restartWorld) {
		pane := w.begin("worker", "claude", "--permission-mode plan")
		w.quit("worker", pane)
		w.backAtShell(pane)
		w.afresh(pane, "TMT_AGENT=claude "+w.tmt+" run worker claude --permission-mode acceptEdits")
		w.shows(pane, "Only a person changes the start options of a member")
		if len(w.given()) != 1 {
			t.Fatalf("started: %+v", w.given())
		}
		// The last of two decides, so their order counts.
		w.afresh(pane, w.tmt+" run worker claude --permission-mode acceptEdits --permission-mode plan")
		w.idle("worker", "claude", pane)
		w.quit("worker", pane)
		w.backAtShell(pane)
		w.afresh(pane, "TMT_AGENT=claude "+w.tmt+" run worker claude --permission-mode plan --permission-mode acceptEdits")
		w.shows(pane, "Only a person changes the start options of a member")
		if len(w.given()) != 2 {
			t.Fatalf("started: %+v", w.given())
		}
		w.afresh(pane, w.tmt+" run worker claude --permission-mode acceptEdits")
		w.shows(pane, "to `claude --permission-mode acceptEdits`")
		w.idle("worker", "claude", pane)
		w.done(w.restart("worker"))
		w.gave(4, "claude", "--permission-mode", "acceptEdits")
	})
	run("a member of an older release", func(t *testing.T, w *restartWorld) {
		forget := func() {
			t.Helper()
			if _, err := w.database().ExecContext(w.ctx, "DELETE FROM identity_start_options"); err != nil {
				t.Fatal(err)
			}
		}
		pane := w.begin("worker", "claude", "--permission-mode plan --add-dir .")
		// The clock learns it from the process, once and without a start.
		forget()
		clock := w.terminal()
		w.say(clock, w.tmt+" tick")
		w.until("the clock to learn", func() bool {
			var known string
			err := w.database().QueryRowContext(w.ctx, "SELECT CAST(options AS TEXT) FROM identity_start_options").Scan(&known)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				t.Fatal(err)
			}
			return strings.Contains(known, `"plan"`)
		})
		if len(w.given()) != 1 {
			t.Fatalf("the clock started an agent: %+v", w.given())
		}
		w.server.Run("send-keys", "-t", clock, "C-c") // It runs until its minute ends.
		w.backAtShell(clock)
		// Another start's record that comes in between stays, with and without
		// one before it.
		store, err := storage.Open(w.ctx, w.root)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		var id core.IdentityID
		if err := w.database().QueryRowContext(w.ctx, "SELECT id FROM identities WHERE name = 'worker'").Scan(&id); err != nil {
			t.Fatal(err)
		}
		record := func(mode string) *core.StartOptions {
			t.Helper()
			options := core.StartOptions{Kept: []string{"--permission-mode", mode}}
			if err := store.Write(w.ctx, func(tx ports.StoreTx) error {
				return tx.Bindings().RecordStartOptions(id, core.DriverClaude, options)
			}); err != nil {
				t.Fatal(err)
			}
			return &options
		}
		for _, before := range []string{"", "acceptEdits"} {
			forget()
			if before != "" {
				record(before)
			}
			read, err := readRecordedStart(w.ctx, store, id, "")
			if err != nil || read.identity == nil {
				t.Fatal(read, err)
			}
			read.resume.PriorBinding.Session.LaunchOwner = nil // as if typed by hand
			other := record("default")
			if err := learnStartOptions(w.ctx, w.root, store, &read); err != nil || !reflect.DeepEqual(read.options[core.DriverClaude].Options, other) {
				t.Fatalf("read %+v, %v", read.options, err)
			}
			if read, err = readRecordedStart(w.ctx, store, id, ""); err != nil || !reflect.DeepEqual(read.options[core.DriverClaude].Options, other) {
				t.Fatalf("stored %+v, %v", read.options, err)
			}
		}
		// A restart learns it too.
		forget()
		w.done(w.restart("worker"))
		w.gave(2, "claude", "--permission-mode", "plan", "--add-dir", ".")
		w.quit("worker", pane)
		w.backAtShell(pane)
		forget()
		status, refused := w.detached("resume", "worker")
		if status != 5 || !strings.Contains(refused, "options with which claude was started are not known") || len(w.given()) != 2 {
			t.Fatalf("exit %d: %s\n%+v", status, refused, w.given())
		}
		w.afresh(pane, w.tmt+" resume worker")
		w.shows(pane, "Start it like this? [y/n]")
		w.say(pane, "y")
		w.idle("worker", "claude", pane)
		w.gaveNone(3, "--permission-mode", "--add-dir")
	})
	// A person sees every saved server before one of them opens in the named host.
	run("a restore into a named host shows the list and asks", func(t *testing.T, w *restartWorld) {
		w.endBuiltInLater()
		pane := w.begin("worker", "claude", "")
		w.saveTeam()
		w.quit("worker", pane)
		w.backAtShell(pane)
		other := filepath.Join(w.dir, "other.sock")
		savedTeam(t, w.root, other, uint64(wallClock{}.NowMs())-60_000, "elsewhere")
		person := w.terminal()
		command := w.tmt + " workspace restore --host pty"
		for _, answer := range []string{"q", ""} {
			w.afresh(person, command)
			w.shows(person, "[Enter = yes, q = stop]")
			if screen := w.screen(person); !strings.Contains(screen, w.server.Socket) || !strings.Contains(screen, other) || len(w.given()) != 1 {
				t.Fatalf("before the answer %q:\n%s\n%+v", answer, screen, w.given())
			}
			w.say(person, answer)
			if answer == "q" {
				w.shows(person, "error: Nothing was restored")
				w.backAtShell(person)
				if len(w.given()) != 1 || w.member("worker").RunningDriver != "" {
					t.Fatalf("started after q: %+v", w.given())
				}
			}
		}
		w.until("the worker runs", func() bool { return w.member("worker").RunningDriver == "claude" })
		w.gave(2, "claude", "--resume")
		w.shows(person, "elsewhere")
	})
	run("a restore asks once for all", func(t *testing.T, w *restartWorld) {
		var panes []string
		for i, words := range []string{"--permission-mode plan", "--append-system-prompt one", "--append-system-prompt two"} {
			name := []string{"first", "second", "third"}[i]
			args := []string{"new-session", "-d", "-P", "-F", "#{pane_id}", "-s", "team", "-c", w.dir, "-e", "PATH=" + w.path, "/bin/sh"}
			if i > 0 {
				args = []string{"new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "=team:", "-c", w.dir, "-e", "PATH=" + w.path, "/bin/sh"}
			}
			pane := strings.TrimSpace(w.server.Run(args...))
			w.say(pane, w.tmt+" run --save "+name+" claude "+words)
			w.idle(name, "claude", pane)
			panes = append(panes, pane)
		}
		w.saveTeam()
		for i, name := range []string{"first", "second", "third"} {
			w.quit(name, panes[i])
			w.backAtShell(panes[i])
		}
		w.server.Run("kill-session", "-t", "=team")
		person := w.terminal()
		w.afresh(person, w.tmt+" workspace restore team --socket "+w.server.Socket)
		w.shows(person, "The others start anyway. [y/n]")
		if screen := w.screen(person); !strings.Contains(screen, "second, third: It would start without these options: --append-system-prompt") ||
			strings.Contains(screen, "  first: It would") || len(w.given()) != 3 {
			t.Fatalf("asked\n%s\n%+v", screen, w.given())
		}
		w.say(person, "")
		w.shows(person, "Type y or n, then Enter. [y/n]")
		w.say(person, "n")
		w.until("first runs", func() bool { return w.member("first").RunningDriver == "claude" })
		w.gave(4, "claude", "--permission-mode", "plan")
		w.shows(person, "resume --accept-missing-options -- second")
		w.backAtShell(person)
		w.shows(person, "Not started, as you answered no: second, third.")
		if len(w.given()) != 4 {
			t.Fatalf("started after a no: %+v", w.given())
		}
		w.afresh(person, w.tmt+" workspace restore")
		w.shows(person, "Which one?")
		w.say(person, "")
		w.shows(person, "The others start anyway. [y/n]")
		w.say(person, "y")
		for _, name := range []string{"second", "third"} {
			w.until(name+" runs", func() bool { return w.member(name).RunningDriver == "claude" })
		}
	})
}
