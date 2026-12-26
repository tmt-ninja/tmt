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
	err := CheckCodex(f.ctx, ports.ProcessSpec{Path: os.Args[0], Dir: f.folder, Env: append(os.Environ(), fakeCodexEnv+"="+f.dir)})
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
	one, gone, two := f.until(EventQuestionOpened), f.until(EventQuestionGone), f.until(EventQuestionOpened)
	if gone.ID != one.ID || gone.State != "over" || two.ID == one.ID || *two.Question.Tool.Command != "two" {
		t.Fatalf("%+v, %+v, %+v", one, gone, two)
	}
	var refused *Refusal
	if err := Answer(f.ctx, f.root, testPane, one.ID, core.FormAnswer{Decision: new(true)}); !errors.As(err, &refused) || refused.Kind != RefusedGone {
		t.Fatal(err)
	}
	if f.received("") != nil {
		t.Fatal("the old question's answer went to the new one")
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
	log := newCommandLog(t.Context(), runtime.Observer{Process: process.Runner{}}, dir, testPane, os.Getpid())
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
