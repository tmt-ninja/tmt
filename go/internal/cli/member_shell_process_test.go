//go:build darwin || linux

package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

type terminalAnswer struct {
	ApprovalsReviewer string
	Ended             *struct{ Code, Signal *int }
	Foreground        string
	Paused            bool
	Running           []string
	Reset             bool
	Pane              string
	Socket            string
	Error             struct{ Code, Message, Fix string }
	Seen              []string
}

func (w *restartWorld) api(operation string, input map[string]any) (answer terminalAnswer) {
	w.t.Helper()
	request, err := json.Marshal(map[string]any{"version": 1, "operation": operation, "input": input})
	if err != nil {
		w.t.Fatal(err)
	}
	res, err := clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: w.tmt, Args: []string{"api"}, Env: w.env, Dir: w.dir,
		Stdin: request, Timeout: 20 * time.Second, MaxOut: 1 << 20})
	if err != nil || json.Unmarshal(res.Stdout, &answer) != nil {
		w.t.Fatalf("%s: %v, %s%s", operation, err, res.Stdout, res.Stderr)
	}
	return answer
}

// person is a terminal of the test's own server, where no agent is above the
// commands. The test itself may run below one, and never counts as a person.
type person struct {
	w    *restartWorld
	pane string
}

func (w *restartWorld) person() person {
	w.t.Helper()
	args := []string{"new-window", "-d", "-P", "-F", "#{pane_id}", "-c", w.dir}
	for _, entry := range w.env {
		args = append(args, "-e", entry)
	}
	p := person{w, strings.TrimSpace(w.server.Run(append(args, "/bin/sh")...))}
	w.server.Run("resize-window", "-t", p.pane, "-x", "160", "-y", "50")
	return p
}

func (p person) shows(text string) {
	p.w.t.Helper()
	p.w.until("showing "+text, func() bool { return strings.Contains(p.w.server.Run("capture-pane", "-p", "-t", p.pane), text) })
}

// typed numbers the commands of a test, so that the screen of the last command
// is never read as the answer of the next one.
var typed atomic.Int64

// answers types a command that asks, and the answer.
func (p person) answers(command, question, answer string) {
	p.w.t.Helper()
	number := typed.Add(1)
	p.w.say(p.pane, fmt.Sprintf("clear; echo asks:$((%d)).; %s %s", number, flavor.Binary, command))
	p.w.until("asking "+question, func() bool {
		screen := p.w.server.Run("capture-pane", "-p", "-t", p.pane)
		return strings.Contains(screen, fmt.Sprintf("asks:%d.", number)) && strings.Contains(screen, question) && strings.Contains(screen, "[y/N]")
	})
	p.w.say(p.pane, answer)
}

// ran types a command and returns its exit status with the screen it left.
func (p person) ran(command string) (status, screen string) {
	p.w.t.Helper()
	number := typed.Add(1)
	p.w.say(p.pane, fmt.Sprintf("clear; %s; echo ended:$((%d)):$?.", command, number))
	p.w.until("ended "+command, func() bool {
		screen = p.w.server.Run("capture-pane", "-p", "-t", p.pane)
		_, rest, ended := strings.Cut(screen, fmt.Sprintf("ended:%d:", number))
		status, _, _ = strings.Cut(rest, ".")
		return ended
	})
	return status, screen
}

// reset is the board's reset, which Core takes only from a person: it reads
// what runs, and the yes names that.
func (p person) reset(id any) terminalAnswer {
	p.w.t.Helper()
	return p.agrees(id, p.w.api("terminal.reset", map[string]any{"identityId": id, "check": true}).Seen)
}

func (p person) agrees(id any, seen []string) (answer terminalAnswer) {
	p.w.t.Helper()
	input, err := json.Marshal(map[string]any{"version": 1, "operation": "terminal.reset", "input": map[string]any{"identityId": id, "seen": append([]string{}, seen...)}})
	if err != nil {
		p.w.t.Fatal(err)
	}
	request := filepath.Join(p.w.dir, "reset-request.json")
	if err := os.WriteFile(request, input, 0o600); err != nil {
		p.w.t.Fatal(err)
	}
	file := filepath.Join(p.w.dir, "reset.json")
	_ = os.Remove(file)
	p.w.say(p.pane, "clear; "+flavor.Binary+" api < "+request+" > "+file+".part; mv "+file+".part "+file)
	p.w.until("reset answered", func() bool {
		raw, err := os.ReadFile(file)
		return err == nil && json.Unmarshal(raw, &answer) == nil
	})
	return answer
}

// The shell that a person opens in a member's terminal takes the commands that
// start its agent, for this member only, and frees the terminal for a start
// from outside (#9080).
func TestAMembersShellStartsItsAgent(t *testing.T) {
	w := newBuiltInWorld(t, "worker")
	id := map[string]any{"identityId": w.member("worker").ID}
	viewer, other := w.person(), w.person()
	view := viewer.pane
	screen := func() string { return w.server.Run("capture-pane", "-p", "-t", view) }
	shows := func(text string) {
		t.Helper()
		w.until("showing "+text, func() bool { return strings.Contains(screen(), text) })
	}
	started := func(count int) {
		t.Helper()
		w.until("started", func() bool { return len(w.starts()) == count })
	}
	// answers types one command in the shell and reads what it wrote.
	answers := func(command string, want string, words ...string) {
		t.Helper()
		status, text := viewer.ran(command)
		if status != want {
			t.Fatalf("%s ended with %s, want %s:\n%s", command, status, want, text)
		}
		for _, word := range words {
			if !strings.Contains(text, word) {
				t.Fatalf("%s does not say %q:\n%s", command, word, text)
			}
		}
	}
	openShell := func() {
		t.Helper()
		if answer := w.api("terminal.relaunch", map[string]any{"identityId": id["identityId"], "kind": "shell"}); answer.Error.Code != "" {
			t.Fatalf("no shell: %+v", answer.Error)
		}
		w.say(view, w.tmt+" attach worker")
		w.say(view, "echo in:$TMT_PTY_PANE.")
		shows("in:" + w.member("worker").Pane + ".")
	}

	w.say(view, w.tmt+" attach worker")
	w.say(view, "hello")
	w.until("answered", func() bool { records := w.records(); return records[len(records)-1].Kind == "stop" })
	w.say(view, "/quit")
	shows("press Enter to leave")
	w.server.Run("send-keys", "-t", view, "Enter")
	openShell()
	place := w.member("worker").Pane

	answers(flavor.Binary+" whoami", "0", "worker (saved)")
	answers(flavor.Binary+" run claude", "5", flavor.Binary+" run -- worker claude")
	// A new name renames the member, and its terminal still proves it.
	answers(flavor.Binary+" this helper", "0", "Renamed worker to helper")
	answers(flavor.Binary+" whoami", "0", "helper (saved)")
	answers(flavor.Binary+" this --save worker", "0", "worker")
	w.run(0, "mv", "worker", "helper")
	w.run(0, "mv", "helper", "worker")
	answers(flavor.Binary+" restart worker", "1", flavor.Binary+" resume -- worker")
	// A start that fails leaves the shell and the member as they were.
	answers(flavor.Binary+" run worker no-such-program", "1")
	answers(flavor.Binary+" whoami", "0", "worker (saved)")

	for count, command := range []string{flavor.Binary + " resume", flavor.Binary + " run worker claude", flavor.Binary + " resume worker"} {
		w.afresh(view, command+"; echo status:$?.")
		started(count + 2)
		if member := w.member("worker"); member.Pane != place {
			t.Fatalf("%s left the terminal: %+v", command, member)
		}
		if answer := w.api("terminal.stream", id); answer.Foreground != "" || answer.Ended != nil {
			t.Fatalf("%s: the agent's terminal answers %+v", command, answer)
		}
		w.say(view, "/quit")
		shows("status:0.")
		if text := screen(); strings.Contains(text, "warning:") {
			t.Fatalf("the end of %s was not recorded:\n%s", command, text)
		}
		if answer := w.api("terminal.stream", id); answer.Foreground != "shell" {
			t.Fatalf("after %s ended the shell is not shown: %+v", command, answer)
		}
	}
	answers(flavor.Binary+" whoami", "0", "worker (saved)")

	check := func() terminalAnswer {
		return w.api("terminal.reset", map[string]any{"identityId": id["identityId"], "check": true})
	}
	busy := func() {
		t.Helper()
		w.afresh(view, "sleep 300")
		w.until("busy", func() bool { return len(check().Running) == 1 })
	}

	// A yes counts only for what the person saw: an agent that took the place of
	// the program since the question lives.
	busy()
	seen := check().Seen
	w.say(other.pane, "clear; "+flavor.Binary+" restart worker")
	other.shows("sleep runs in the shell of worker's terminal and will end.")
	other.shows("[y/N]")
	w.server.Run("send-keys", "-t", view, "C-c")
	w.afresh(view, flavor.Binary+" resume; echo status:$?.")
	started(5)
	w.until("bound", func() bool {
		return w.api("terminal.stream", id).Foreground == "" && w.member("worker").RunningDriver == "claude"
	})
	ended := len(w.ended())
	w.say(other.pane, "y")
	other.shows("could not be freed")
	if answer := other.agrees(id["identityId"], seen); answer.Error.Code != "TERMINAL_CHANGED" || !strings.Contains(answer.Error.Message, "Nothing was ended") {
		t.Fatalf("an old yes: %+v", answer)
	}
	w.say(view, "still here")
	w.until("answered", func() bool { records := w.records(); return records[len(records)-1].Kind == "stop" })
	if len(w.ended()) != ended || len(w.starts()) != 5 {
		t.Fatalf("an old yes ended the new agent: %+v", w.records())
	}
	w.say(view, "/quit")
	shows("status:0.")

	// From outside, a program in the shell is named before it is ended.
	busy()
	status, refusal := w.detached("restart", "worker")
	if status != 1 || !strings.Contains(refusal, "sleep runs in the shell") || !strings.Contains(refusal, flavor.Binary+" restart -- worker") {
		t.Fatalf("restart over a busy shell: %d %s", status, refusal)
	}
	// A yes that was typed before the question answers nothing.
	w.server.Run("send-keys", "-t", other.pane, "clear; "+flavor.Binary+" restart worker", "Enter", "y", "Enter")
	other.shows("sleep runs in the shell of worker's terminal and will end.")
	other.shows("[y/N]")
	w.say(other.pane, "n")
	other.shows("Nothing was ended")
	if running := check().Running; len(running) != 1 || running[0] != "sleep" {
		t.Fatalf("an early yes ended the program: %q", running)
	}
	other.answers("restart worker", "sleep runs in the shell", "y")
	started(6)
	if member := w.settled("worker", "done"); member.Pane != place {
		t.Fatalf("the restart left the terminal: %+v", member)
	}

	// A reset ends the agent, and keeps the member and its terminal.
	if answer := other.reset(id["identityId"]); !answer.Reset || len(answer.Running) != 1 || answer.Running[0] != "claude" {
		t.Fatalf("reset: %+v", answer)
	}
	if answer := w.api("terminal.stream", id); answer.Ended == nil || answer.Pane != place {
		t.Fatalf("after the reset: %+v", answer)
	}
	// The board's row says so at once.
	if state := w.member("worker").Session.Activity.State; state != "ended" {
		t.Fatalf("after the reset the member is %q", state)
	}
	w.run(0, "restart", "worker")
	started(7)
}

// Neither a suspended agent nor a terminal that does not answer holds a member
// for good: a restart says the real result, and frees both (#9080).
func TestARestartFreesAStuckTerminal(t *testing.T) {
	w := newBuiltInWorld(t, "worker")
	w.until("started", func() bool { return len(w.starts()) == 1 })
	bin := filepath.Dir(w.tmt)
	tool := func(path string, args ...string) ports.Bounded {
		t.Helper()
		res, err := clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: path, Args: args, Env: w.env, Dir: w.dir, Timeout: 5 * time.Second, MaxOut: 8 << 20})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	// stop suspends this test's own program that runs executable with word.
	stop := func(executable, word string) int {
		t.Helper()
		table := tool("/bin/ps", "-A", "-ww", "-o", "pid=,args=")
		for line := range strings.Lines(string(table.Stdout)) {
			fields := strings.Fields(line)
			if len(fields) < 2 || fields[1] != filepath.Join(bin, executable) || !strings.Contains(line, word) {
				continue
			}
			pid, err := strconv.Atoi(fields[0])
			if err != nil || pid <= 1 {
				t.Fatalf("no process in %q", line)
			}
			if status := tool("/bin/kill", "-STOP", strconv.Itoa(pid)).ExitCode; status != 0 {
				t.Fatalf("could not suspend %q: %d", line, status)
			}
			return pid
		}
		t.Fatalf("%s does not run:\n%s", executable, table.Stdout)
		return 0
	}
	place := w.member("worker").Pane

	stop("claude", "")
	w.until("paused", func() bool {
		return w.api("terminal.stream", map[string]any{"identityId": w.member("worker").ID}).Paused
	})
	w.run(0, "restart", "worker")
	w.until("restarted", func() bool { return len(w.starts()) == 2 })
	if member := w.settled("worker", "done", "failed"); member.Operation.State != "done" || member.Pane != place {
		t.Fatalf("after a suspended agent: %+v", member)
	}

	supervisor := stop(flavor.Binary, "__pty-serve")
	status, refusal := w.detached("restart", "worker")
	if status != 1 || !strings.Contains(refusal, "does not answer") || !strings.Contains(refusal, flavor.Binary+" restart -- worker") {
		t.Fatalf("restart over a silent terminal: %d %s", status, refusal)
	}
	w.person().answers("restart worker", "the last turn may be lost", "y")
	w.until("started", func() bool { return len(w.starts()) == 3 })
	if member := w.settled("worker", "done", "failed"); member.Operation.State != "done" || !strings.HasPrefix(member.Pane, "pty_") || member.Pane == place {
		t.Fatalf("after a silent terminal: %+v", member)
	}
	if left := tool("/bin/ps", "-o", "args=", "-p", strconv.Itoa(supervisor)); strings.Contains(string(left.Stdout), "__pty-serve") {
		t.Fatalf("the silent supervisor %d is left: %s", supervisor, left.Stdout)
	}
}

func TestNameOutsideAMembersTerminalOffersRun(t *testing.T) {
	for _, tmux := range []bool{false, true} {
		app := application{caller: callerSelector{lookup: func(key string) (string, bool) { return "", tmux && key == "TMUX_PANE" }}}
		var stdout, stderr bytes.Buffer
		code := app.run(t.Context(), []string{"this", "scout"}, &stdout, &stderr)
		if offered := strings.Contains(stderr.String(), flavor.Binary+" run -- scout claude"); code != 3 || offered == tmux {
			t.Fatalf("in tmux %v: exit %d, %q", tmux, code, stderr.String())
		}
	}
}

// An agent that a person started there cannot be taken in. The words name that
// agent, and say that the command begins a new conversation.
func TestAnAgentStartedByHandOutsideMembersIsToldTheWay(t *testing.T) {
	app := application{caller: callerSelector{lookup: func(key string) (string, bool) {
		if key == "CODEX_THREAD_ID" {
			return "019c0000-0000-7000-8000-000000000001", true
		}
		return "", false
	}}}
	var stdout, stderr bytes.Buffer
	code := app.run(t.Context(), []string{"this", "scout"}, &stdout, &stderr)
	said := stderr.String()
	if code != 3 || !strings.Contains(said, "TMT cannot take in the agent") ||
		!strings.Contains(said, "Start a new conversation in a terminal of its own with: "+flavor.Binary+" run -- scout codex") {
		t.Fatalf("exit %d, %q", code, said)
	}
}

// A process of another terminal, with worker's variables, is not in worker's
// terminal, also while worker's shell runs.
func TestAnotherTerminalIsNotTheMember(t *testing.T) {
	w := newBuiltInWorld(t, "worker")
	w.until("started", func() bool { return len(w.starts()) == 1 })
	id := map[string]any{"identityId": w.member("worker").ID}
	someone := w.person()
	// A start that is not finished refuses the reset.
	w.until("reset", func() bool { return someone.reset(id["identityId"]).Reset })
	if answer := w.api("terminal.relaunch", map[string]any{"identityId": id["identityId"], "kind": "shell"}); answer.Error.Code != "" {
		t.Fatalf("no shell: %+v", answer.Error)
	}
	worker := w.api("terminal.stream", id)
	if worker.Foreground != "shell" || worker.Socket == "" {
		t.Fatalf("no shell in worker's terminal: %+v", worker)
	}
	viewer := w.person()
	for _, entry := range []string{"TMT_PTY_PANE=" + worker.Pane, "TMT_PTY_SOCKET=" + worker.Socket} {
		w.say(viewer.pane, "export '"+entry+"'")
	}
	w.say(viewer.pane, "unset TMUX TMUX_PANE")
	for _, command := range []string{"whoami", "resume", "this worker", "unbind"} {
		if status, text := viewer.ran(flavor.Binary + " " + command); status == "0" {
			t.Fatalf("tmt %s passed as worker:\n%s", command, text)
		}
	}
	if after := w.api("terminal.stream", id); after.Foreground != "shell" || after.Pane != worker.Pane || len(w.starts()) != 1 {
		t.Fatalf("worker's terminal changed: %+v", after)
	}
}
