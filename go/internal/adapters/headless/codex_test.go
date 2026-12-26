//go:build darwin || linux

package headless

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/privatedir"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

func (f *fixture) write(name, text string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte(text), 0600); err != nil {
		f.t.Fatal(err)
	}
}

// Trust is what a person has on record, with nothing against it. A flag of the
// start and a file of the project are neither.
func TestTrustHasToBeOnRecord(t *testing.T) {
	for _, tc := range []struct {
		name, layers string
		trusted      bool
	}{
		{"on record", `[{"name":{"type":"user"},"config":{"projects":{"FOLDER":{"trust_level":"trusted"}}}}]`, true},
		{"by a flag", `[{"name":{"type":"sessionFlags"},"config":{"projects":{"FOLDER":{"trust_level":"trusted"}}}}]`, false},
		{"by the project", `[{"name":{"type":"project"},"config":{"projects":{"FOLDER":{"trust_level":"trusted"}}}}]`, false},
		{"contradicted", `[{"name":{"type":"user"},"config":{"projects":{"FOLDER":{"trust_level":"trusted"}}}},
			{"name":{"type":"system"},"config":{"projects":{"FOLDER":{"trust_level":"untrusted"}}}}]`, false},
		{"contradicted in the project", `[{"name":{"type":"user"},"config":{"projects":{"FOLDER":{"trust_level":"trusted"}}}},
			{"name":{"type":"project"},"config":{"projects":{"FOLDER":{"trust_level":"untrusted"}}}}]`, false},
		{"switched off", `[{"name":{"type":"user"},"disabledReason":"off","config":{"projects":{"FOLDER":{"trust_level":"trusted"}}}}]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, "trusted")
			f.write("config.json", strings.ReplaceAll(`{"projects":{"FOLDER":{"trust_level":"trusted"}},"layers":`+tc.layers+`}`, "FOLDER", f.folder))
			_, err := f.agent.Open(f.ctx, Start{Folder: f.folder})
			var refused *NotTrustedError
			if tc.trusted && err != nil || !tc.trusted && !errors.As(err, &refused) {
				t.Fatal(err)
			}
			if started := f.received("thread/start") != nil; started != tc.trusted {
				t.Fatalf("a conversation was started: %t", started)
			}
		})
	}
}

func TestOnlyATriedVersionRunsHeadless(t *testing.T) {
	for version, fits := range map[string]bool{"fake/0.180.0 (x)": true, "fake/0.181.0-alpha.2 (x)": true, "fake/1.0.0": true,
		"fake/0.179.9 (x)": false, "fake/unknown": false, "": false} {
		if err := knowsHeadless(version); (err == nil) != fits {
			t.Errorf("%q: %v", version, err)
		}
	}
	f := newFixture(t, "trusted")
	f.write("version", "0.170.0")
	err := CheckCodex(f.ctx, runtime.Observer{Process: process.Runner{}}, ports.ProcessSpec{Path: os.Args[0], Dir: f.folder, Env: append(os.Environ(), fakeCodexEnv+"="+f.dir)})
	if err == nil || !strings.Contains(err.Error(), "too old") {
		t.Fatal(err)
	}
}

// TMT asks a person only what it can show, and tells Codex so at once.
func TestCodexGetsNoAnswerToWhatIsNotShown(t *testing.T) {
	for _, say := range []string{"nowhere", "typed", "helper", "patch", "patch large"} {
		t.Run(say, func(t *testing.T) {
			f := newFixture(t, "trusted")
			f.serve()
			f.say(say, false)
			if notice := f.until(EventNotice); !strings.Contains(notice.Text, "refused") {
				t.Fatal(notice)
			}
			f.until(EventTurnEnded)
			if got := f.received(""); len(got) != 1 || got[0]["refused"] == nil {
				t.Fatal(got)
			}
			stream, err := ReadStream(f.ctx, f.root, testPane, 0, 0)
			if err != nil || len(stream.Questions) != 0 ||
				slices.ContainsFunc(stream.Events, func(event Event) bool { return event.Kind == EventQuestionOpened }) {
				t.Fatalf("%+v, %v", stream, err)
			}
		})
	}
}

func TestAPermissionShowsAllThatItAllows(t *testing.T) {
	f := newFixture(t, "trusted")
	f.serve()
	f.say("wider", false)
	if reason := *f.until(EventQuestionOpened).Question.Tool.Reason; !strings.Contains(reason, "network") || !strings.Contains(reason, "example.com") {
		t.Fatal(reason)
	}
	f = newFixture(t, "trusted")
	f.serve()
	f.say("patch @@", false)
	want := core.FormFileChange{Path: "/work/a", To: "/work/b", Change: "update", Diff: "@@"}
	if files := f.until(EventQuestionOpened).Question.Tool.Files; len(files) != 1 || files[0] != want {
		t.Fatalf("%+v", files)
	}
}

func TestAQuestionEndsWithItsRequestOrItsTurn(t *testing.T) {
	f := newFixture(t, "trusted")
	f.serve()
	f.say("twice", false)
	one, gone, notice := f.until(EventQuestionOpened), f.until(EventQuestionGone), f.until(EventNotice)
	if gone.ID != one.ID || gone.State != "over" || !strings.Contains(notice.Text, "refused") {
		t.Fatalf("%+v, %+v, %+v", one, gone, notice)
	}
	f.until(EventTurnEnded)
	var refused *Refusal
	if err := Answer(f.ctx, f.root, testPane, one.ID, core.FormAnswer{Decision: new(true)}); !errors.As(err, &refused) || refused.Kind != RefusedGone {
		t.Fatal(err)
	}
	if got := f.received(""); len(got) != 1 || got[0]["refused"] == nil {
		t.Fatalf("Codex got %v", got)
	}

	f = newFixture(t, "trusted")
	f.serve()
	f.say("quiet", false)
	asked := f.until(EventQuestionOpened)
	for i, want := range []string{"", RefusedGone} {
		err := Answer(f.ctx, f.root, testPane, asked.ID, core.FormAnswer{Decision: new(true)})
		if want == "" && err != nil || want != "" && (!errors.As(err, &refused) || refused.Kind != want) {
			t.Fatalf("answer %d: %v", i, err)
		}
	}
	if err := Interrupt(f.ctx, f.root, testPane); err != nil {
		t.Fatal(err)
	}
	if gone := f.until(EventQuestionGone); gone.ID != asked.ID || gone.State != "answered" {
		t.Fatal(gone)
	}
}

// heldInput is the input of an agent that takes a line only when it is let.
type heldInput struct{ line, let chan string }

func (h heldInput) Write(line []byte) (int, error) {
	h.line <- string(line)
	<-h.let
	return len(line), nil
}
func (heldInput) Close() error                     { return nil }
func (heldInput) SetWriteDeadline(time.Time) error { return nil }

// While an answer goes out, its question stays. A second one under the same ID
// takes both away, so no answer can go to the wrong one.
func TestAnAnswerGoesToTheQuestionItWasFor(t *testing.T) {
	in := heldInput{make(chan string, 1), make(chan string)}
	codex := &Codex{wire: newWire(in), events: make(chan Event, 16), stopping: make(chan struct{}),
		questions: make(map[string]*codexQuestion), changes: make(map[string][]core.FormFileChange)}
	ask := func(command string) {
		codex.ask(wireMessage{ID: json.RawMessage("7"), Method: "item/commandExecution/requestApproval",
			Params: json.RawMessage(`{"cwd":"/work","command":"` + command + `"}`)})
	}
	ask("one")
	one := <-codex.events
	answered, asked := make(chan error, 1), make(chan struct{})
	go func() { answered <- codex.Answer(t.Context(), one.ID, core.FormAnswer{Decision: new(true)}) }()
	<-in.line
	go func() { ask("two"); close(asked) }()
	select {
	case event := <-codex.events:
		t.Fatalf("before the answer was out: %+v", event)
	case <-time.After(100 * time.Millisecond):
	}
	in.let <- ""
	if err := <-answered; err != nil {
		t.Fatal(err)
	}
	if refused := <-in.line; !strings.Contains(refused, "error") {
		t.Fatal(refused)
	}
	in.let <- ""
	<-asked
	gone, notice := <-codex.events, <-codex.events
	if gone.ID != one.ID || gone.Answer == nil || gone.Answer.Decision != "allow" || notice.Kind != EventNotice || len(codex.questions) != 0 {
		t.Fatalf("%+v, %+v, %d open", gone, notice, len(codex.questions))
	}
	// Codex calls it over once. Nothing is left that an answer could reach.
	codex.resolved(json.RawMessage("7"))
	for _, id := range []string{one.ID, "2"} {
		if err := codex.Answer(t.Context(), id, core.FormAnswer{Decision: new(true)}); !errors.Is(err, ErrQuestionGone) {
			t.Fatal(err)
		}
	}
	if len(in.line) != 0 || len(codex.events) != 0 {
		t.Fatal("something else went out")
	}

	// A refusal must also end the first question without waiting for a resolution.
	close(in.let)
	ask("three")
	first := <-codex.events
	codex.ask(wireMessage{ID: json.RawMessage("7"), Method: "item/commandExecution/requestApproval",
		Params: json.RawMessage(`{"command":"four"}`)})
	if len(codex.questions) != 0 || len(codex.events) != 2 || len(in.line) != 1 {
		t.Fatalf("%d open, %d events, %d writes", len(codex.questions), len(codex.events), len(in.line))
	}
	gone, notice = <-codex.events, <-codex.events
	if gone.Kind != EventQuestionGone || gone.ID != first.ID || gone.Answer != nil || notice.Kind != EventNotice {
		t.Fatalf("%+v, %+v", gone, notice)
	}
	if refused := <-in.line; !strings.Contains(refused, "error") {
		t.Fatal(refused)
	}
	if err := codex.Answer(t.Context(), first.ID, core.FormAnswer{Decision: new(true)}); !errors.Is(err, ErrQuestionGone) || len(in.line) != 0 {
		t.Fatalf("answer after refusal: %v, %d writes", err, len(in.line))
	}
}

// An end that does not name the running turn ends nothing.
func TestATurnEndNamesItsTurn(t *testing.T) {
	f := newFixture(t, "trusted")
	f.serve()
	f.say("vague", false)
	asked := f.until(EventQuestionOpened)
	if notice := f.until(EventNotice); !strings.Contains(notice.Text, "without saying which") {
		t.Fatal(notice)
	}
	stream, err := ReadStream(f.ctx, f.root, testPane, 0, 0)
	if err != nil || !stream.Working || len(stream.Questions) != 1 ||
		slices.ContainsFunc(stream.Events, func(event Event) bool { return event.Kind == EventTurnEnded }) {
		t.Fatalf("%+v, %v", stream, err)
	}
	if err := Answer(f.ctx, f.root, testPane, asked.ID, core.FormAnswer{Decision: new(true)}); err != nil {
		t.Fatal(err)
	}
	if ended := f.until(EventTurnEnded); ended.State != "done" {
		t.Fatal(ended)
	}
}

// Codex can end while the reason of a refusal is on its way.
func TestARefusalOutlivesItsAgent(t *testing.T) {
	for range 5 {
		f := newFixture(t, "trusted")
		f.serve()
		f.say("exits", false)
		asked := f.until(EventQuestionOpened)
		_ = Answer(f.ctx, f.root, testPane, asked.ID, core.FormAnswer{Decision: new(false), Reason: new("not now")})
		f.left <- <-f.left
		if shown := f.screen.String(); !strings.Contains(shown, "not its reason") {
			t.Fatal(shown)
		}
	}
}

// The reason of a refusal belongs to the turn that asked. When that turn is
// over it begins no other one, and the person is told.
func TestAReasonBeginsNoTurn(t *testing.T) {
	f := newFixture(t, "trusted")
	f.serve()
	f.say("command", false)
	asked := f.until(EventQuestionOpened)
	if err := Answer(f.ctx, f.root, testPane, asked.ID, core.FormAnswer{Decision: new(false), Reason: new("not now")}); err != nil {
		t.Fatal(err)
	}
	if notice := f.until(EventNotice); !strings.Contains(notice.Text, "reason") {
		t.Fatal(notice)
	}
	if len(f.received("turn/start")) != 1 || len(f.received("thread/queue/add")) != 0 || len(f.received("turn/steer")) != 1 {
		t.Fatal("the reason went elsewhere")
	}
}

// Whatever Codex does, a stop returns.
func TestStopReturns(t *testing.T) {
	for _, say := range []string{"flood", "deaf"} {
		t.Run(say, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, "trusted")
			if _, err := f.agent.Open(f.ctx, Start{Folder: f.folder}); err != nil {
				t.Fatal(err)
			}
			// Nobody takes its events, and one message fills its input.
			bounded, cancel := context.WithTimeout(f.ctx, time.Second)
			defer cancel()
			_, _ = f.agent.Send(bounded, Message{ID: "1", Text: say})
			_, _ = f.agent.Send(bounded, Message{ID: "2", Text: strings.Repeat("x", 1<<20)})
			ended := make(chan struct{})
			go func() { f.agent.Stop(); close(ended) }()
			select {
			case <-ended:
			case <-time.After(3*codexStopGrace + 2*time.Second):
				t.Fatal("the stop hangs")
			}
		})
	}
}

// A lost message could be the end of a turn, so the agent ends and says why.
func TestABrokenMessageEndsTheAgent(t *testing.T) {
	f := newFixture(t, "trusted")
	f.serve()
	f.say("wordy", false)
	f.until(EventTurnEnded)
	_, _ = Send(f.ctx, f.root, testPane, Message{ID: "m", Text: "broken"})
	f.left <- <-f.left
	if shown := f.screen.String(); !strings.Contains(shown, "broken message") {
		t.Fatal(shown)
	}
}

// Before a planned stop the runner takes nothing new, and it says so while a
// turn runs.
func TestARunnerRestsOnlyBetweenTurns(t *testing.T) {
	f := newFixture(t, "trusted")
	f.serve()
	f.say("command", false)
	if rests, err := Rest(f.ctx, f.root, testPane); rests || err != nil {
		t.Fatal(rests, err)
	}
	if working, err := Working(f.ctx, f.root, testPane); !working || err != nil {
		t.Fatal(working, err)
	}
	if err := Interrupt(f.ctx, f.root, testPane); err != nil {
		t.Fatal(err)
	}
	f.until(EventTurnEnded)
	if rests, err := Rest(f.ctx, f.root, testPane); !rests || err != nil {
		t.Fatal(rests, err)
	}
	if outcome, err := Send(f.ctx, f.root, testPane, Message{ID: "m", Text: "say more"}); outcome != OutcomeRefused || err == nil {
		t.Fatal(outcome, err)
	}
	if len(f.received("turn/start")) != 1 {
		t.Fatal("a turn began")
	}
}

// A known command stays known when nothing ties it to the agent any more, and
// a note that could not be written is written later.
func TestACommandStaysKnownUntilItEnds(t *testing.T) {
	child := exec.Command("/bin/sleep", "300")
	sys.OwnProcessGroup(child)
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	reaped := make(chan struct{})
	go func() { _ = child.Wait(); close(reaped) }()
	t.Cleanup(func() { _ = child.Process.Kill(); <-reaped })
	root := shortDir(t)
	dir, err := privatedir.Open(root, directory, true)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	observer := runtime.Observer{Process: process.Runner{}}
	self, err := observer.Observe(t.Context(), os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	log := commandLog{observer: observer, dir: dir, pane: testPane, agent: self.Incarnation}
	// Another process that has the agent's number by now is not the agent.
	log.agent = runtime.Incarnation{PID: os.Getpid(), Start: "ps-v1:Sun Nov 29 10:30:00 2020"}
	if log.look(t.Context()); len(log.known) != 0 {
		t.Fatal(log.known)
	}
	log.agent = self.Incarnation
	if told := log.look(t.Context()); told != "" || !slices.ContainsFunc(log.known, func(c Command) bool { return c.PID == child.Process.Pid }) {
		t.Fatal(told, log.known)
	}
	log.known = slices.DeleteFunc(log.known, func(c Command) bool { return c.PID != child.Process.Pid })
	log.agent = runtime.Incarnation{} // As after the agent's own end.
	log.unwritten = true
	if told := log.look(t.Context()); told == "" || len(log.known) != 1 || log.unwritten {
		t.Fatal(told, log.known, log.unwritten)
	}
	body, err := os.ReadFile(filepath.Join(root, directory, noteName(testPane)))
	var noted []Command
	if err != nil || json.Unmarshal(body, &noted) != nil || !slices.Equal(noted, log.known) {
		t.Fatal(string(body), err)
	}
	_ = child.Process.Kill()
	<-reaped
	if log.look(t.Context()); len(log.known) != 0 {
		t.Fatal(log.known)
	}
}

func TestMemberSettingsApplyToTheNextTurn(t *testing.T) {
	f := newFixture(t, "trusted")
	f.serve()
	f.say("command", false)
	opened := f.until(EventQuestionOpened)
	var stored core.TurnOptions
	change := func(patch map[string]any) (*SettingsDocument, error) {
		return f.agent.ChangeSettings(f.ctx, SettingsRequest{IdentityID: "one", Set: patch}, func() (core.TurnOptions, error) { return stored, nil }, func(next core.TurnOptions) error { stored = next; return nil })
	}
	if _, err := change(map[string]any{"fast": true, "permission": "allow"}); err == nil || stored.Fast != nil {
		t.Fatal("part of a refused change took effect")
	}
	if _, err := change(map[string]any{"model": "unknown"}); err == nil {
		t.Fatal("unlisted model accepted")
	}
	if _, err := change(map[string]any{"effort": "unknown"}); err == nil {
		t.Fatal("unlisted effort accepted")
	}
	doc, err := change(map[string]any{"effort": "medium", "fast": true, "model": "small"})
	if err != nil || doc.Fast.Source != "own" || doc.Effort.Value != "medium" || doc.Model.Source != "own" || doc.Permission.Supported || doc.MCP.Reason == "" {
		t.Fatalf("%+v %v", doc, err)
	}
	if doc.Effort.Running != "low" || doc.Fast.Running != false || doc.Model.Running != nil || !slices.Equal(doc.Effort.Choices, []string{"low", "medium"}) || !slices.Equal(doc.Model.Choices, []string{"small", "basic"}) {
		t.Fatalf("menu or running values: %+v", doc)
	}
	f.until(EventSettings)
	calls := f.received("thread/settings/update")
	if len(calls) != 1 || calls[0]["serviceTier"] != "priority" || calls[0]["effort"] != "medium" || calls[0]["model"] != "small" || len(f.received("turn/start")) != 1 || len(f.received("turn/steer")) != 0 {
		t.Fatal(calls)
	}
	stream, err := ReadStream(f.ctx, f.root, testPane, 0, 0)
	if err != nil || !stream.Working || len(stream.Questions) != 1 || stream.Questions[0].ID != opened.ID {
		t.Fatal(stream, err)
	}
	if _, err := change(map[string]any{"model": "basic"}); err == nil || !strings.Contains(err.Error(), "low") {
		t.Fatal("missing effort alternative", err)
	}
	if _, err := change(map[string]any{"model": "basic", "effort": "low"}); err == nil || !strings.Contains(err.Error(), "off") || len(f.received("thread/settings/update")) != 1 {
		t.Fatal("incompatible fast mode reached the provider", err)
	}
	doc, err = change(map[string]any{"fast": false})
	if err != nil || doc.Effort.Value != "medium" || doc.Effort.Running != "low" || doc.Fast.Running != nil {
		t.Fatalf("another reader changed a different key: %+v %v", doc, err)
	}
	f.until(EventSettings)
	doc, err = change(map[string]any{"fast": nil, "effort": nil, "model": nil})
	if err != nil || doc.Fast.Source != "inherited" || doc.Effort.Value != "low" || stored != (core.TurnOptions{}) {
		t.Fatal(doc, err)
	}
}
