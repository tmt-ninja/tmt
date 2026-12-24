//go:build darwin || linux

package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// evaluatorWorld is a private store and PATH. Its agents are scripts: no test
// can start a real provider or use an account.
type evaluatorWorld struct {
	*testing.T
	app     application
	root    string
	bin     string
	marks   int
	tty     *os.File // one terminal serves every command of a test
	input   io.Writer
	display *focusTerminalOutput
}

func newEvaluatorWorld(t *testing.T) *evaluatorWorld {
	t.Helper()
	w := &evaluatorWorld{T: t, root: t.TempDir(), bin: t.TempDir()}
	for key, value := range map[string]string{flavor.EnvHome: w.root, "HOME": t.TempDir(), "XDG_CONFIG_HOME": t.TempDir(), "TMPDIR": t.TempDir(),
		"TMUX": "", "TMUX_PANE": "", "TERM": "xterm", "PATH": w.bin + ":/usr/bin:/bin"} {
		t.Setenv(key, value)
	}
	w.tty, w.input, w.display = personTerminal(t)
	w.app = systemApplication()
	w.as(callerShellChain)
	return w
}

func (w *evaluatorWorld) as(chain string) {
	w.app.caller.lookup, w.app.caller.ancestry = callerKindLookup(nil), callerKindPS(chain, nil, nil)
}

func (w *evaluatorWorld) program(name, code string) string {
	w.Helper()
	path := filepath.Join(w.bin, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+code+"\n"), 0700); err != nil {
		w.Fatal(err)
	}
	return path
}

func (w *evaluatorWorld) list() (view evaluatorListReport) {
	w.Helper()
	var stdout, stderr bytes.Buffer
	if code := w.app.run(w.Context(), []string{"evaluator", "ls", "--json"}, &stdout, &stderr); code != 0 || json.Unmarshal(stdout.Bytes(), &view) != nil {
		w.Fatalf("ls: exit %d\n%s%s", code, &stdout, &stderr)
	}
	return view
}

// terminal runs a command as a person would, with typed input, and returns
// what the terminal showed.
func (w *evaluatorWorld) terminal(status int, typed string, args ...string) string {
	w.Helper()
	from := len(w.display.String())
	if _, err := io.WriteString(w.input, typed); err != nil {
		w.Fatal(err)
	}
	app := w.app
	app.stdin = w.tty
	code := app.run(w.Context(), args, w.tty, w.tty)
	// A marker behind the output shows that all of it has arrived.
	w.marks++
	mark := fmt.Sprintf("[end %d]", w.marks)
	if _, err := io.WriteString(w.tty, mark); err != nil {
		w.Fatal(err)
	}
	var shown string
	waitForPrivateFake(w.T, w.Context(), func() (done bool, err error) {
		shown, _, done = strings.Cut(w.display.String()[from:], mark)
		return done, nil
	})
	if code != status {
		w.Fatalf("%v: exit %d, want %d\n%s", args, code, status, shown)
	}
	return shown
}

func (w *evaluatorWorld) shows(text string, wants ...string) {
	w.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			w.Errorf("missing %q in:\n%s", want, text)
		}
	}
}

func TestBuiltInEvaluatorsMatchTheDriverTable(t *testing.T) {
	seen := 0
	for _, name := range drivers.NativeExecutables() {
		builtIn := builtInEvaluators[name]
		if (drivers.NativeDriverEvaluator(name) == drivers.BuiltInEvaluator) != (builtIn != nil) {
			t.Errorf("%s: the table and the command disagree", name)
		}
		if builtIn != nil {
			seen++
		}
	}
	if seen != len(builtInEvaluators) {
		t.Errorf("%d of %d evaluators belong to a driver", seen, len(builtInEvaluators))
	}
}

// An argument is readable by every local process, so a driver has to declare it.
func TestAnInputInAnArgumentIsDeclared(t *testing.T) {
	w := newEvaluatorWorld(t)
	view := w.list()
	for name, builtIn := range builtInEvaluators {
		command := builtIn.Command(drivers.EvaluatorRequest{Input: []byte("INPUTCANARY"), Schema: []byte("{}"), Model: "m", Effort: "low"})
		visible := strings.Contains(strings.Join(slices.Concat(command.Args, command.Env), "\n"), "INPUTCANARY")
		i := slices.IndexFunc(view.Evaluators, func(row evaluatorRow) bool { return row.Name == name })
		if i < 0 {
			t.Fatalf("%s is not listed", name)
		}
		row := view.Evaluators[i]
		told := strings.Contains(strings.Join(row.Limits, "\n"), "other programs on this computer can read")
		if row.ShowsInput == nil || *row.ShowsInput != visible || told != visible {
			t.Errorf("%s: input in an argument is %v, declared %v, told %v", name, visible, row.ShowsInput, told)
		}
	}
}

func TestOnlyAPersonInATerminalChangesEvaluators(t *testing.T) {
	w := newEvaluatorWorld(t)
	judge := w.program("judge", "exit 0")
	for _, args := range [][]string{{"add", "local", "--", judge}, {"rm", "local"}, {"default", "claude", "--model", "m"}} {
		args = append([]string{"evaluator"}, args...)
		var stdout, stderr bytes.Buffer
		if code := w.app.run(t.Context(), args, &stdout, &stderr); code != 5 || !strings.Contains(stderr.String(), "Only the user") {
			t.Errorf("%v without a terminal: exit %d %s", args, code, &stderr)
		}
	}
	// An agent that has a real terminal is still an agent.
	w.as(callerProviderChain)
	w.shows(w.terminal(5, "", "evaluator", "add", "local", "--", judge), "Only the user")
	w.as(callerShellChain)
	w.shows(w.terminal(0, "y\n", "evaluator", "add", "local", "--", judge), "Nothing changed")
	if view := w.list(); len(view.Evaluators) != 3 || view.Default != nil {
		t.Fatalf("a refused change was stored: %+v", view)
	}

	shown := w.terminal(0, "local\n", "evaluator", "add", "local", "--", "judge", "--hidden", "a\u202eb", "")
	w.shows(shown, "program: \""+judge+"\"", `argument: "--hidden"`, `a\u202eb`, "without a sandbox", "does not check its sign-in", "Evaluator added")
	shown = w.terminal(0, "local\n", "evaluator", "default", "local")
	w.shows(shown, "Default evaluator local", "Default saved")
	view := w.list()
	if last := view.Evaluators[len(view.Evaluators)-1]; last.Name != "local" || last.State != "ready" || last.Kind != "custom" || last.ReportsCost != nil ||
		strings.Join(last.Argv, "|") != judge+"|--hidden|a\u202eb|" || view.Default == nil || view.Default.Name != "local" {
		t.Fatalf("stored = %+v", view)
	}
	w.shows(w.terminal(5, "local\n", "evaluator", "add", "local", "--", judge), "Remove it first")
	if err := os.Remove(judge); err != nil {
		t.Fatal(err)
	}
	if last := w.list().Evaluators[3]; last.State != "not_installed" {
		t.Errorf("a removed program is %s", last.State)
	}
	w.shows(w.terminal(0, "", "evaluator", "rm", "local"), "Evaluator removed", "no default now")
	if view := w.list(); len(view.Evaluators) != 3 || view.Default != nil {
		t.Fatalf("after rm = %+v", view)
	}
}

func TestEvaluatorRefusalsComeBeforeTheQuestion(t *testing.T) {
	w := newEvaluatorWorld(t)
	judge := w.program("judge", "exit 0")
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"driver name":   {[]string{"add", "pi", "--", judge}, "is reserved"},
		"none":          {[]string{"add", "none", "--", judge}, "is reserved"},
		"bad name":      {[]string{"add", "My Judge", "--", judge}, "lowercase"},
		"no program":    {[]string{"add", "local", "--", "nosuchprogram"}, "Could not find"},
		"no model":      {[]string{"default", "codex"}, "--model"},
		"option model":  {[]string{"default", "codex", "--model", "Bad Name"}, "must be a model name"},
		"extra effort":  {[]string{"default", "agy", "--model", "m", "--effort", "low"}, "--effort does not apply"},
		"wrong effort":  {[]string{"default", "claude", "--model", "m", "--effort", "max"}, "low, medium or high"},
		"unknown":       {[]string{"default", "gone"}, "No evaluator has this name"},
		"not an option": {[]string{"default", "pi", "--model", "m"}, "No evaluator has this name"},
	} {
		status := 1
		if strings.HasPrefix(tc.want, "No evaluator") {
			status = 3
		}
		if shown := w.terminal(status, "", append([]string{"evaluator"}, tc.args...)...); !strings.Contains(shown, tc.want) {
			t.Errorf("%s: %s", name, shown)
		}
		// An agent hears only that this is for the user, whatever else is wrong.
		var stdout, stderr bytes.Buffer
		if code := w.app.run(t.Context(), append([]string{"evaluator"}, tc.args...), &stdout, &stderr); code == 0 || !strings.Contains(stderr.String(), "Only the user can do this") {
			t.Errorf("%s without a terminal: exit %d %s", name, code, &stderr)
		}
	}
	choice := core.EvaluatorChoice{Name: "codex", Model: "m"}
	if setting, reason := settleEvaluatorChoice(builtInEvaluators["codex"], &choice); setting != "" || choice.Effort != "low" {
		t.Errorf("default effort = %q %q", choice.Effort, reason)
	}
	if setting, _ := settleEvaluatorChoice(nil, &core.EvaluatorChoice{Name: "local", Model: "m"}); setting != "model" {
		t.Error("a custom command took a model")
	}
}

func TestEvaluatorStateIsReadEachTimeAndSaysItsLimits(t *testing.T) {
	w := newEvaluatorWorld(t)
	store, err := storage.Open(t.Context(), home.Root{Dir: w.root, Database: filepath.Join(w.root, home.DatabaseName)})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	for _, row := range w.list().Evaluators {
		if row.State != "not_installed" {
			t.Errorf("%s = %s", row.Name, row.State)
		}
	}
	if lines := detectedEvaluatorLines(w.bin); len(lines) != 0 {
		t.Errorf("nothing is installed, but lines = %q", lines)
	}
	w.program("codex", `[ "$1" = --version ] && echo "codex-cli 0.179.0" || echo "Logged in using ChatGPT" >&2`)
	w.program("agy", `echo 1.0.0`)
	w.program("pi", `exit 1`)
	// The lines come from PATH alone: running an agent here would leave this file.
	ran := filepath.Join(w.bin, "ran")
	w.program("claude", `: > "`+ran+`"`)
	lines := strings.Join(detectedEvaluatorLines(w.bin), "\n")
	w.shows(lines, "claude: has an evaluator (needs version ", "codex: has an evaluator (needs version 0.179.0 or later and a sign-in)", "agy: has an evaluator (needs version 1.6.1 or later and a sign-in)", "pi: no evaluator")
	if _, err := os.Lstat(ran); !os.IsNotExist(err) {
		t.Errorf("an agent ran for the install lines: %v", err)
	}
	view := w.list()
	if row := view.Evaluators[1]; row.Name != "codex" || row.State != "ready" || row.SignIn != "ChatGPT" || !*row.LoadsUserInstructions || !*row.ReadsFiles || *row.ReportsCost {
		t.Errorf("codex = %+v", row)
	}
	var human bytes.Buffer
	if err := view.Human(&human); err != nil {
		t.Fatal(err)
	}
	w.shows(human.String(), "no default", "own global instructions for codex", "can look at files", "saves each run", "only after a run")
}
