//go:build darwin || linux

package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// call is api with the answer that the operation has.
func (w *restartWorld) call(answer any, operation string, input map[string]any) {
	w.t.Helper()
	request, err := json.Marshal(map[string]any{"version": 1, "operation": operation, "input": input})
	if err != nil {
		w.t.Fatal(err)
	}
	res, err := clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: w.tmt, Args: []string{"api"}, Env: w.env, Dir: w.dir,
		Stdin: request, Timeout: 20 * time.Second, MaxOut: 1 << 20})
	if err != nil || res.ExitCode != 0 || json.Unmarshal(res.Stdout, answer) != nil {
		w.t.Fatalf("%s: %v, %s%s", operation, err, res.Stdout, res.Stderr)
	}
}

// besideOf is what the list says about the start of name.
func (w *restartWorld) besideOf(name string) *core.StartedBeside {
	w.t.Helper()
	var listed struct {
		Identities []struct {
			Name          string
			StartedBeside *core.StartedBeside
		}
	}
	if err := json.Unmarshal([]byte(w.run(0, "ls", "--json")), &listed); err != nil {
		w.t.Fatal(err)
	}
	for _, member := range listed.Identities {
		if member.Name == name {
			return member.StartedBeside
		}
	}
	w.t.Fatalf("%s is not listed", name)
	return nil
}

// A start that somebody types in a member's extra terminal keeps whose terminal
// it was; a start anywhere else keeps nothing (#9082).
func TestAStartInAnExtraTerminalNamesItsOwner(t *testing.T) {
	w := newBuiltInWorld(t, "worker")
	w.until("started", func() bool { return len(w.starts()) == 1 })
	worker := w.member("worker")
	var opened struct{ TerminalID string }
	w.call(&opened, "terminal.open", map[string]any{"identityId": worker.ID})
	screen := func() string {
		t.Helper()
		var screen struct{ Text string }
		w.call(&screen, "terminal.read", map[string]any{"terminalId": opened.TerminalID})
		return screen.Text
	}
	// terminal.run takes a command only while the shell itself is in the
	// foreground. Each program of its startup files, and each command typed
	// before, is there until it ends; the shell draws its prompt after that.
	types := func(command string) {
		t.Helper()
		w.until("at the prompt before "+command, func() bool {
			text := strings.TrimSpace(screen())
			return strings.HasSuffix(text, "$") || strings.HasSuffix(text, "#")
		})
		var submitted struct{ Submitted bool }
		w.call(&submitted, "terminal.run", map[string]any{"identityId": worker.ID, "terminalId": opened.TerminalID, "command": command})
	}
	reads := func(text string) {
		t.Helper()
		w.until("showing "+text, func() bool {
			return strings.Contains(strings.ReplaceAll(screen(), "\n", ""), text)
		})
	}
	if w.besideOf("worker") != nil {
		t.Fatal("a start outside every extra terminal names an owner")
	}
	types(flavor.Binary + " this worker")
	reads("worker is already running")
	types("clear; " + flavor.Binary + " whoami")
	reads("This terminal belongs to no member")
	types("clear; " + flavor.Binary + " run --save fresh claude")
	w.until("started", func() bool { return len(w.starts()) == 2 })
	w.until("the owner", func() bool {
		beside := w.besideOf("fresh")
		return beside != nil && string(beside.OwnerID) == worker.ID && beside.AtMs > 0
	})
	if fresh := w.member("fresh"); fresh.Pane == opened.TerminalID || !strings.HasPrefix(fresh.Pane, "pty_") {
		t.Fatalf("fresh has no terminal of its own: %+v", fresh)
	}
}

// Outside every member's terminal, "this NAME" of a stopped member asks a
// person once and continues it. Nobody else is asked, and learns the command.
func TestThisContinuesAStoppedMemberOnceAPersonAgrees(t *testing.T) {
	w := newBuiltInWorld(t, "worker")
	w.until("started", func() bool { return len(w.starts()) == 1 })
	outside := w.person()
	w.say(outside.pane, "unset TMUX TMUX_PANE")
	if status, text := outside.ran(flavor.Binary + " this worker"); status != "5" || !strings.Contains(text, "worker is already running") {
		t.Fatalf("a running member: %s\n%s", status, text)
	}
	w.until("a turn", func() bool {
		w.run(0, "talk", "worker", "hello", "--detach")
		records := w.records()
		return records[len(records)-1].Kind == "stop"
	})
	w.run(0, "stop", "--close", "worker")

	command := flavor.Binary + " resume -- worker"
	if status, text := outside.ran(flavor.Binary + " this worker </dev/null"); status != "3" || !strings.Contains(text, "worker is stopped") || !strings.Contains(text, command) {
		t.Fatalf("without a person: %s\n%s", status, text)
	}
	outside.answers("this worker", "Continue worker here?", "n")
	outside.shows(command)
	if len(w.starts()) != 1 {
		t.Fatal("a no started the member")
	}
	outside.answers("this worker", "Continue worker here?", "y")
	w.until("continued", func() bool { return len(w.starts()) == 2 })
	if starts := w.starts(); !starts[1].Resumed || starts[1].Session != starts[0].Session {
		t.Fatalf("another conversation: %+v", starts)
	}
	if beside := w.besideOf("worker"); beside != nil {
		t.Fatalf("a terminal of nobody has an owner: %+v", beside)
	}
}

// The shell of a member's ended agent starts another member in a terminal of its
// own, and shows it there (#9082).
func TestAMembersShellStartsAnotherMemberInItsOwnTerminal(t *testing.T) {
	w := newBuiltInWorld(t, "worker")
	w.until("started", func() bool { return len(w.starts()) == 1 })
	worker := w.member("worker")
	view := w.person()
	w.until("reset", func() bool { return view.reset(worker.ID).Reset })
	if answer := w.api("terminal.relaunch", map[string]any{"identityId": worker.ID, "kind": "shell"}); answer.Error.Code != "" {
		t.Fatalf("no shell: %+v", answer.Error)
	}
	w.say(view.pane, w.tmt+" attach worker")
	w.say(view.pane, "echo in:$TMT_PTY_PANE.")
	view.shows("in:" + worker.Pane + ".")
	for count, command := range []string{"run --save other claude", "resume other"} {
		w.say(view.pane, "clear; "+flavor.Binary+" "+command+"; echo status:$?.")
		w.until("started", func() bool { return len(w.starts()) == count+2 })
		if other := w.member("other"); other.Pane == worker.Pane || !strings.HasPrefix(other.Pane, "pty_") {
			t.Fatalf("%s: %+v", command, other)
		}
		if w.besideOf("other") != nil {
			t.Fatalf("%s: a member's own terminal is no extra one", command)
		}
		w.say(view.pane, "hello other")
		w.until("answered", func() bool {
			records := w.records()
			last := records[len(records)-1]
			return last.Kind == "stop" && last.Session == w.starts()[count+1].Session
		})
		w.run(0, "stop", "other")
		view.shows("press Enter to leave")
		w.server.Run("send-keys", "-t", view.pane, "Enter")
		view.shows("status:")
		if answer := w.api("terminal.stream", map[string]any{"identityId": worker.ID}); answer.Foreground != "shell" || answer.Pane != worker.Pane {
			t.Fatalf("after %s worker's terminal answers %+v", command, answer)
		}
	}
}
