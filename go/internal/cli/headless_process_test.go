//go:build darwin || linux

package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/headless"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// A member goes headless and comes back, with one conversation all the way.
// What a headless start would miss is said before its agent is stopped, and a
// start that fails returns it to its previous host.
func TestAMemberGoesHeadlessAndComesBack(t *testing.T) {
	// The built-in terminal's socket has to fit its short limit.
	dir, err := os.MkdirTemp("", "tmt-hl-")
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
	buildPrivateFixture(t, t.Context(), tmt, "../../cmd/tmt")
	buildPrivateFixture(t, t.Context(), filepath.Join(bin, "codex"), "../../test/fixtures/fakeagent")
	w := newRestartWorldIn(t, world, tmt, bin)
	settings := filepath.Join(w.dir, "codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(settings), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte("# mine\nmodel = \"x\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.mode("codex-automatic", true)
	w.start("worker", "codex")
	session := w.member("worker").Resume.Session
	refused := func(code string, words ...string) {
		t.Helper()
		starts := len(w.starts())
		res, err := clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: w.tmt, Args: append([]string{"restart", "--host", "headless"}, words...), Env: w.env, Dir: w.dir, Timeout: 20 * time.Second, MaxOut: 1 << 20})
		if err != nil || res.ExitCode == 0 || !strings.Contains(string(res.Stderr), code) {
			t.Fatalf("exit %d (%v), want %q: %s%s", res.ExitCode, err, code, res.Stdout, res.Stderr)
		}
		if len(w.starts()) != starts || len(w.ended()) != 0 || w.member("worker").Operation != nil {
			t.Fatalf("a refusal changed the member: %+v", w.records())
		}
	}
	refused("requires a headless member", "--now", "worker")
	refused("switched off", "worker")
	refused("keeps the agent", "--new", "worker")
	refused("keeps the agent", "--model", "other", "worker")
	w.run(0, "config", "set", "experimental.headless", "true", "--global")
	w.mode("codex-untrusted", true)
	refused("trust", "worker")
	w.mode("codex-untrusted", false)

	t.Cleanup(func() {
		if t.Failed() {
			files, _ := filepath.Glob(filepath.Join(w.root.Dir, "run", "*"))
			listed, _ := json.Marshal(w.member("worker"))
			t.Logf("%s\n%q", listed, files)
		}
	})
	lives := func(place string, states ...string) listedMember {
		t.Helper()
		starts := len(w.starts())
		member := w.restart("worker", states...)
		if member.Operation.State != "done" {
			t.Fatalf("to %s: %+v\n%+v\n%s", place, member.Operation, w.records(), w.screens())
		}
		last := w.starts()[len(w.starts())-1]
		if place == "pty" && last.Reviewer != "guardian_subagent" {
			t.Fatalf("return reviewer: %+v", last)
		}
		if place == "headless" {
			snapshot, err := headless.ReadStream(w.ctx, w.root, member.Pane, 0, 0)
			if err != nil || snapshot.Reviewer != "guardian_subagent" {
				t.Fatalf("reviewer in chat: %+v %v", snapshot, err)
			}
		}
		if len(w.starts()) != starts+1 || last.Session != session || !last.Resumed || (last.Prompt == "headless") != (place == "headless") {
			t.Fatalf("to %s: %+v", place, w.starts())
		}
		return member
	}
	noTerminal := func(why string) {
		t.Helper()
		w.until("no built-in terminal after "+why, func() bool {
			return !strings.Contains(w.system("/bin/ps", "-A", "-o", "args="), " __pty-serve "+filepath.Join(w.root.Dir, "pty"))
		})
	}
	oldPane := w.member("worker").Pane
	w.mode("codex-refuse", true)
	if back := w.restart("worker", "--host", "headless"); back.Operation.State != "failed" ||
		back.Pane == oldPane || !strings.Contains(back.Operation.Reason, "started again in a new tmux window (pane "+back.Pane+"), in its conversation") || !strings.HasPrefix(back.Pane, "%") {
		t.Fatalf("%+v %+v", back, back.Operation)
	}
	noTerminal("a failed start")
	w.mode("codex-refuse", false)

	lives("headless", "--host", "headless")

	if listed := w.run(0, "ls"); !strings.Contains(listed, "headless") {
		t.Fatalf("ls does not say it:\n%s", listed)
	}
	if check := w.api("member.headlessCheck", map[string]any{"identityId": w.member("worker").ID}); check.Error.Code != "" || check.ApprovalsReviewer != "guardian_subagent" {
		t.Fatalf("%+v", check)
	}

	// A message starts a turn, and nothing reaches the terminal.
	w.run(0, "talk", "--detach", "--no-reply", "worker", "please ask")
	stream := func() *headless.Stream {
		answer, err := headless.ReadStream(w.ctx, w.root, w.member("worker").Pane, 0, 0)
		if err != nil {
			t.Fatalf("%v\n%s", err, w.screens())
		}
		return answer
	}
	w.until("the question", func() bool { return len(stream().Questions) == 1 })
	question := stream().Questions[0]
	// All four surfaces should agree even before any stream event is read by the board.
	board := func(op string, input map[string]any) []byte {
		request, err := json.Marshal(map[string]any{"version": 1, "operation": op, "input": input})
		if err != nil {
			t.Fatal(err)
		}
		res, err := clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: w.tmt, Args: []string{"api"}, Env: w.env, Dir: w.dir, Stdin: request, Timeout: 20 * time.Second, MaxOut: 1 << 20})
		if err != nil || res.ExitCode != 0 {
			t.Fatalf("%s: %v %s%s", op, err, res.Stdout, res.Stderr)
		}
		return res.Stdout
	}
	id := w.member("worker").ID
	for _, raw := range [][]byte{[]byte(w.run(0, "ls", "--json")), []byte(w.run(0, "ls", "--json", "worker")), board("board.members", map[string]any{}), board("member.stream", map[string]any{"identityId": id})} {
		var got struct {
			Wait       *headless.Wait
			Identities []struct {
				ID   string
				Wait *headless.Wait
			}
		}
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		for _, member := range got.Identities {
			if member.ID == id {
				got.Wait = member.Wait
			}
		}
		if got.Wait == nil || got.Wait.Kind != "approval" || got.Wait.SinceMs != question.OpenedMs || !slices.Contains(got.Wait.Actions, "moveNow") {
			t.Fatalf("missing wait: %s", raw)
		}
	}
	if got := w.run(0, "ls", "worker"); !strings.Contains(got, "Run touch x?") {
		t.Fatalf("missing wait: %s", got)
	}
	db := w.database()
	checkWaiting := func(want bool) {
		t.Helper()
		var waiting bool
		err := db.QueryRowContext(w.ctx, "SELECT EXISTS(SELECT 1 FROM identity_metadata WHERE identity_id=? AND key=? AND value='waiting')",
			w.member("worker").ID, questionMark).Scan(&waiting)
		if err != nil || waiting != want {
			t.Fatalf("question marker %v, want %v: %v, events %+v", waiting, want, err, stream().Events)
		}
	}
	checkWaiting(true)
	if tool := question.Form.Tool; tool == nil || tool.Command == nil || *tool.Command != "touch x" {
		t.Fatalf("%+v", question)
	}
	// This test may itself run below an agent. The tmux server does not.
	answer := map[string]any{"formId": question.ID, "answer": map[string]any{"decision": "allow"}}
	request, _ := json.Marshal(map[string]any{"version": 1, "operation": "forms.answer", "input": answer})
	if err := os.WriteFile(filepath.Join(w.dir, "answer.json"), request, 0o600); err != nil {
		t.Fatal(err)
	}
	person := w.person()
	if status, screen := person.ran(flavor.Binary + " api < answer.json"); status != "0" || !strings.Contains(screen, `"delivered":true`) {
		t.Fatalf("exit %s: %s", status, screen)
	}
	if status, screen := person.ran(flavor.Binary + " api < answer.json"); status == "0" || !strings.Contains(screen, "FORM_CLOSED") && !strings.Contains(screen, "FORM_NOT_FOUND") {
		t.Fatalf("a second answer, exit %s: %s", status, screen)
	}
	w.until("the turn to end", func() bool { return !stream().Working })
	checkWaiting(false)
	// Its hooks run below the runner and reach the member all the same.
	w.until("the member to be idle", func() bool { return w.member("worker").Session.Activity.State == "idle" })

	lives("headless")

	// A runner that says nothing may be in a turn, so it is not stopped.
	socket := headless.SocketPath(w.root, w.member("worker").Pane)
	if err := os.Rename(socket, socket+"x"); err != nil {
		t.Fatal(err)
	}
	starts := len(w.starts())
	silent := w.restart("worker", "--host", "pty")
	if silent.Operation.State != "failed" || !strings.Contains(silent.Operation.Reason, "nothing was stopped") || len(w.starts()) != starts || silent.RunningDriver != "codex" {
		t.Fatalf("%+v %+v", silent, silent.Operation)
	}
	if err := os.Rename(socket+"x", socket); err != nil {
		t.Fatal(err)
	}

	// Killed, it can end nothing itself. Its command must not go on alone.
	w.run(0, "talk", "--detach", "--no-reply", "worker", "please run")
	command, runner := 0, 0
	w.until("the command", func() bool {
		for _, record := range w.records() {
			if record.Kind == "command" {
				_, _ = fmt.Sscan(record.Prompt, &command, &runner)
			}
		}
		notes, _ := filepath.Glob(filepath.Join(w.root.Dir, "run", "*.commands"))
		return command != 0 && len(notes) == 1
	})
	if killed, err := os.FindProcess(runner); err != nil || killed.Kill() != nil {
		t.Fatalf("no runner to kill: %d", runner)
	}
	w.until("the command to end", func() bool {
		return !strings.Contains(w.system("/bin/ps", "-A", "-o", "pid=,comm="), fmt.Sprintf("%d /bin/sleep", command))
	})
	lives("headless")
	// A plain resume finds it where it lived.
	w.run(0, "stop", "worker")
	w.run(0, "resume", "worker")
	if last := w.starts()[len(w.starts())-1]; last.Prompt != "headless" || last.Session != session || !last.Resumed {
		t.Fatalf("a plain resume: %+v", last)
	}
	w.until("the runner after a resume", func() bool {
		_, err := headless.ReadStream(w.ctx, w.root, w.member("worker").Pane, 0, 0)
		return err == nil
	})
	// From there it can move into any tmux pane, as every member can.
	w.run(0, "stop", "worker")
	w.say(w.person().pane, flavor.Binary+" resume --move -- worker")
	w.until("the member in a tmux pane", func() bool {
		last := w.starts()[len(w.starts())-1]
		return strings.HasPrefix(w.member("worker").Pane, "%") && last.Prompt != "headless" && last.Session == session && last.Resumed
	})
	if listed := w.run(0, "ls"); strings.Contains(listed, "headless") {
		t.Fatalf("ls still says headless:\n%s", listed)
	}
	lives("headless", "--host", "headless")
	// After the screen's confirmation it interrupts once, then requests
	// an ordinary move. No Stop hook is sent for this turn.
	w.run(0, "talk", "--detach", "--no-reply", "worker", "please ask again")
	w.until("a waiting question", func() bool {
		return len(stream().Questions) == 1 && w.member("worker").Session.Activity.State == "waiting"
	})
	interrupted := stream().Questions[0].ID
	if answer := w.api("member.interrupt", map[string]any{"identityId": id}); answer.Error.Code != "" {
		t.Fatal(answer)
	}
	w.until("an interrupted turn to release the member", func() bool {
		s := stream()
		return !s.Working && len(s.Questions) == 0 && slices.ContainsFunc(s.Events, func(e headless.Event) bool {
			return e.Kind == headless.EventQuestionGone && e.ID == interrupted && e.State == "over" && e.Answer == nil
		}) && w.member("worker").Session.Activity.State == "idle"
	})
	lives("pty", "--host", "pty")
	// A queued message wins the gap between the two calls. The original
	// confirmation must not end this next turn.
	lives("headless", "--host", "headless")
	w.run(0, "talk", "--detach", "--no-reply", "worker", "please ask again")
	w.until("another question", func() bool { return len(stream().Questions) == 1 })
	first := stream().Questions[0].ID
	if outcome, err := headless.Send(w.ctx, w.root, w.member("worker").Pane, headless.Message{ID: talkUUID(), Text: "please ask after this turn", After: true}); err != nil || outcome != headless.OutcomeAccepted {
		t.Fatalf("queue: %s %v", outcome, err)
	}
	if answer := w.api("member.interrupt", map[string]any{"identityId": id}); answer.Error.Code != "" {
		t.Fatal(answer)
	}
	w.until("the queued turn to ask its own question", func() bool {
		s := stream()
		return s.Working && len(s.Questions) == 1 && s.Questions[0].ID != first && slices.ContainsFunc(s.Events, func(e headless.Event) bool {
			return e.Kind == headless.EventQuestionGone && e.ID == first && e.State == "over" && e.Answer == nil
		})
	})
	next := stream().Questions[0].ID
	w.run(0, "restart", "--host", "pty", "--", id)
	waiting := w.settled("worker", "waiting")
	if s := stream(); len(s.Questions) != 1 || s.Questions[0].ID != next || waiting.Session.Activity.State != "waiting" {
		t.Fatalf("the ordinary move lost the new question: %+v", s)
	}
	move := "restart --host pty --now -- " + id
	if got := w.run(1, "restart", "--host", "pty", "--now", "--json", "worker"); !strings.Contains(got, "HUMAN_REQUIRED") {
		t.Fatalf("noninteractive move: %s", got)
	}
	person.answers(move, "will not be asked again", "n")
	person.shows("Nothing changed")
	if got := w.member("worker"); got.Operation == nil || got.Operation.ID != waiting.Operation.ID || len(stream().Questions) != 1 || stream().Questions[0].ID != next {
		t.Fatal("declining changed the waiting move")
	}
	// Finish the waiting move before taking the socket away. Otherwise
	// its worker can fail the ordinary move during the next confirmation.
	confirmMove := func(command, previous string) {
		t.Helper()
		starts, beforeMove := len(w.starts()), len(w.records())
		person.answers(command, "running step will end", "y")
		person.shows("Restart requested")
		moved := w.settled("worker", "done", "failed")
		lastMove := w.starts()[len(w.starts())-1]
		if moved.Operation.ID == previous || moved.Operation.State != "done" || len(w.starts()) != starts+1 || !lastMove.Resumed || lastMove.Session != session || lastMove.Prompt == "headless" {
			t.Fatalf("move now: %+v %+v", moved.Operation, w.records())
		}
		interrupts := 0
		for _, record := range w.records()[beforeMove:] {
			if record.Kind == "interrupt" {
				interrupts++
			}
		}
		if interrupts != 1 {
			t.Fatalf("want one interrupt: %+v", w.records())
		}
	}
	confirmMove(move, waiting.Operation.ID)

	// A separate question with no ordinary move pending. Keep the socket
	// unreachable through confirmation and the move to prove it needs no reply.
	unreachable := lives("headless", "--host", "headless")
	w.run(0, "talk", "--detach", "--no-reply", "worker", "please ask before going silent")
	w.until("the question before the runner falls silent", func() bool {
		s := stream()
		return s.Working && len(s.Questions) == 1 && s.Questions[0].ID != next
	})
	socket = headless.SocketPath(w.root, unreachable.Pane)
	if err := os.Rename(socket, socket+"x"); err != nil {
		t.Fatal(err)
	}
	fallback := w.api("member.interrupt", map[string]any{"identityId": id})
	if fallback.Error.Code != "MEMBER_UNAVAILABLE" || fallback.Error.Fix != flavor.Binary+" "+move {
		t.Fatalf("no terminal fallback: %+v", fallback)
	}
	// Losing folder trust also prevents the reviewer lookup. The same
	// conversation must still reach the terminal without an inferred option.
	w.mode("codex-untrusted", true)
	confirmMove(strings.TrimPrefix(fallback.Error.Fix, flavor.Binary+" "), unreachable.Operation.ID)
	w.mode("codex-untrusted", false)
	if got := w.starts()[len(w.starts())-1]; got.Reviewer != "" {
		t.Fatalf("unexpected reviewer override: %+v", got)
	}
	if screen := w.run(0, "check", "--capture-only", "worker"); strings.Count(screen, "Could not confirm the Codex reviewer") != 1 {
		t.Fatalf("missing reviewer warning: %s", screen)
	}
	w.run(0, "talk", "--detach", "--no-reply", "worker", "in a terminal again")
	w.until("the message in the terminal", func() bool {
		return slices.ContainsFunc(w.records(), func(r fakeAgentRecord) bool {
			return r.Kind == "prompt" && strings.Contains(r.Prompt, "in a terminal again")
		})
	})

	w.mode("codex-refuse", true)
	member := w.restart("worker", "--host", "headless")
	if member.Operation.State != "failed" || !strings.Contains(member.Operation.Reason, "the test refuses it") ||
		!strings.Contains(member.Operation.Reason, "started again in the built-in terminal, in its conversation") {
		t.Fatalf("%+v\n%s", member.Operation, w.screens())
	}
	last := w.starts()[len(w.starts())-1]
	if last.Session != session || !last.Resumed || last.Prompt == "headless" || member.RunningDriver != "codex" {
		t.Fatalf("not back: %+v %+v", last, member)
	}
	if body, err := os.ReadFile(settings); err != nil || string(body) != "# mine\nmodel = \"x\"\n" {
		t.Fatalf("Codex's settings changed: %q %v", body, err)
	}
	named, err := os.ReadFile(filepath.Join(w.dir, "named.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(named)) {
		var start struct{ Params map[string]any }
		if err := json.Unmarshal([]byte(line), &start); err != nil {
			t.Fatal(err)
		}
		if start.Params["approvalsReviewer"] != "guardian_subagent" {
			t.Errorf("wrong reviewer: %s", line)
		}
		for _, field := range []string{"cwd", "sandbox", "approvalPolicy"} {
			if text, _ := start.Params[field].(string); text == "" {
				t.Errorf("a start does not name its %s: %s", field, line)
			}
		}
	}
	if !slices.ContainsFunc(w.records(), func(r fakeAgentRecord) bool { return r.Kind == "answer" }) {
		t.Errorf("no answer arrived: %+v", w.records())
	}
	w.run(0, "stop", "worker")
	w.run(0, "rm", "--force", "worker")
	noTerminal("a removed member")
}
