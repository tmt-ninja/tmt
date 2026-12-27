//go:build darwin || linux

package headless

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const testPane = "pty_0123456789abcdef0123456789abcdef"

type fixture struct {
	t       *testing.T
	ctx     context.Context
	root    home.Root
	dir     string // the fake's
	folder  string
	agent   *Codex
	stop    context.CancelFunc
	left    chan []Command
	screen  *lockedBuffer
	below   func(context.Context, int) (bool, error)
	cursor  uint64
	observe func(Event) error
}

type lockedBuffer struct {
	mu sync.Mutex
	bytes.Buffer
}

func (b *lockedBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.Write(data)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.String()
}

// shortDir has a short path, for a socket's name is short.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "tmt-hl-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func newFixture(t *testing.T, trust string) *fixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	f := &fixture{t: t, ctx: ctx, root: home.Root{Dir: shortDir(t)}, dir: shortDir(t), folder: t.TempDir(), screen: &lockedBuffer{}}
	settings := map[string]any{"projects": map[string]any{f.folder: map[string]string{"trust_level": trust}}}
	body, _ := json.Marshal(settings)
	if err := os.WriteFile(f.dir+"/config.json", body, 0600); err != nil {
		t.Fatal(err)
	}
	agent, err := StartCodex(ctx, runtime.Observer{Process: process.Runner{}}, ports.ProcessSpec{Path: os.Args[0], Dir: f.folder,
		Env: append(os.Environ(), fakeCodexEnv+"="+f.dir)}, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	f.agent = agent
	t.Cleanup(agent.Stop)
	f.below = func(context.Context, int) (bool, error) { return false, nil }
	return f
}

func (f *fixture) serve() {
	f.t.Helper()
	conversation, err := f.agent.Open(f.ctx, Start{Folder: f.folder, Model: "small", Effort: "low"})
	if err != nil {
		f.t.Fatal(err)
	}
	ctx, stop := context.WithCancel(f.ctx)
	f.stop, f.left = stop, make(chan []Command, 1)
	go func() {
		left, err := Serve(ctx, Member{Root: f.root, Pane: testPane, Agent: f.agent, Conversation: conversation,
			Observer: runtime.Observer{Process: process.Runner{}}, Screen: f.screen, BelowAgent: f.below, ObserveTurn: f.observe})
		if err != nil {
			f.t.Error(err)
		}
		f.left <- left
	}()
	f.t.Cleanup(func() { stop(); <-f.left })
	for {
		if _, err := ReadStream(f.ctx, f.root, testPane, 0, 0); err == nil {
			return
		} else if f.ctx.Err() != nil {
			f.t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (f *fixture) say(text string, after bool) {
	f.t.Helper()
	if outcome, err := Send(f.ctx, f.root, testPane, Message{ID: "m", Text: text, After: after}); outcome != OutcomeAccepted || err != nil {
		f.t.Fatalf("%q: %s, %v", text, outcome, err)
	}
}

// until reads on from the last event to the first one of kind.
func (f *fixture) until(kind EventKind) Event {
	f.t.Helper()
	for {
		stream, err := ReadStream(f.ctx, f.root, testPane, f.cursor, time.Second)
		if err != nil || f.ctx.Err() != nil {
			f.t.Fatalf("no %s: %v", kind, err)
		}
		for _, event := range stream.Events {
			f.cursor = event.Cursor
			if event.Kind == kind {
				return event
			}
		}
	}
}

func (f *fixture) received(method string) []map[string]any {
	f.t.Helper()
	body, err := os.ReadFile(f.dir + "/received.jsonl")
	if err != nil {
		f.t.Fatal(err)
	}
	var found []map[string]any
	for line := range strings.Lines(string(body)) {
		var message struct {
			ID     any
			Method string
			Params map[string]any
			Result map[string]any
			Error  map[string]any
		}
		if err := json.Unmarshal([]byte(line), &message); err != nil {
			f.t.Fatal(err)
		}
		if message.Method != method {
			continue
		}
		if method == "" {
			message.Params = message.Result
			if message.Error != nil {
				message.Params = map[string]any{"refused": message.Error["message"]}
			}
		}
		found = append(found, message.Params)
	}
	return found
}

// Every start names the folder, sandbox, policy and reviewer.
func TestCodexStartNamesWhatItMayDo(t *testing.T) {
	for _, tc := range []struct {
		name, settings     string
		start              Start
		method             string
		sandbox            string
		approval, reviewer string
	}{
		{"nothing is set", `{}`, Start{}, "thread/start", "workspace-write", "on-request", "user"},
		{"Codex's settings", `{"sandbox_mode":"read-only","approval_policy":"untrusted","approvals_reviewer":"auto_review"}`,
			Start{}, "thread/start", "read-only", "untrusted", "auto_review"},
		{"the member's options", `{"sandbox_mode":"danger-full-access","approval_policy":"never"}`,
			Start{Sandbox: "read-only", Approval: "on-request", Reviewer: "guardian_subagent", Conversation: "thread-9"}, "thread/resume", "read-only", "on-request", "guardian_subagent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, "trusted")
			var settings map[string]any
			if err := json.Unmarshal([]byte(tc.settings), &settings); err != nil {
				t.Fatal(err)
			}
			settings["projects"] = map[string]any{f.folder: map[string]string{"trust_level": "trusted"}}
			body, _ := json.Marshal(settings)
			if err := os.WriteFile(f.dir+"/config.json", body, 0600); err != nil {
				t.Fatal(err)
			}
			tc.start.Folder = f.folder
			conversation, err := f.agent.Open(f.ctx, tc.start)
			if err != nil || tc.start.Conversation != "" && conversation != tc.start.Conversation {
				t.Fatal(conversation, err)
			}
			started := f.received(tc.method)
			if len(started) != 1 || started[0]["cwd"] != f.folder || started[0]["sandbox"] != tc.sandbox ||
				started[0]["approvalPolicy"] != tc.approval || started[0]["approvalsReviewer"] != tc.reviewer {
				t.Fatalf("%s: %v", tc.method, started)
			}
		})
	}
}

// A folder without trust gets no conversation, for Codex would record the
// trust by itself.
func TestCodexRefusesAFolderWithoutTrust(t *testing.T) {
	for _, trust := range []string{"", "untrusted"} {
		f := newFixture(t, trust)
		var refused *NotTrustedError
		if _, err := f.agent.Open(f.ctx, Start{Folder: f.folder}); !errors.As(err, &refused) || refused.Folder != f.folder {
			t.Fatalf("trust %q: %v", trust, err)
		}
		if f.received("thread/start") != nil {
			t.Fatal("a conversation was started")
		}
	}
}

func TestTrustOfALinkedWorktreeIsItsMainOnes(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	main, linked := filepath.Join(base, "main"), filepath.Join(base, "linked")
	inside := filepath.Join(linked, "a", "b")
	for _, dir := range []string{filepath.Join(main, ".git", "worktrees", "linked"), inside} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	link := "gitdir: " + filepath.Join(main, ".git", "worktrees", "linked") + "\n"
	if err := os.WriteFile(filepath.Join(linked, ".git"), []byte(link), 0600); err != nil {
		t.Fatal(err)
	}
	// The main one does not know it yet.
	if got := trustPlaces(inside); !slices.Equal(got, []string{inside, linked}) {
		t.Fatal(got)
	}
	back := filepath.Join(main, ".git", "worktrees", "linked", "gitdir")
	if err := os.WriteFile(back, []byte(filepath.Join(linked, ".git")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := trustPlaces(inside); !slices.Equal(got, []string{inside, linked, main}) {
		t.Fatal(got)
	}
}

func TestRunnerReportsAProviderTurnWithoutHooks(t *testing.T) {
	f := newFixture(t, "trusted")
	events := make(chan Event, 4)
	f.observe = func(e Event) error { events <- e; return nil }
	f.serve()
	f.say("say record me", false)
	f.until(EventTurnEnded)
	for _, want := range []Event{{Kind: EventTurnStarted}, {Kind: EventMessage, Text: "say record me"}, {Kind: EventTurnEnded, Text: "record me"}} {
		select {
		case got := <-events:
			if got.ID != "turn-1" || got.Kind != want.Kind || got.Text != want.Text {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		default:
			t.Fatalf("missing %+v", want)
		}
	}
}

func TestRunnerCarriesATurn(t *testing.T) {
	f := newFixture(t, "trusted")
	f.serve()
	f.say("say hello\x1b]0;stolen\x07 there", false)
	if said := f.until(EventMessage); !strings.HasPrefix(said.Text, "say hello") {
		t.Fatal(said)
	}
	if part := f.until(EventTextPart); part.Text != "h" || part.ID != "text-1" {
		t.Fatal(part)
	}
	if text := f.until(EventText); !strings.HasPrefix(text.Text, "hello") || text.ID != "text-1" {
		t.Fatal(text)
	}
	if ended := f.until(EventTurnEnded); ended.State != "done" {
		t.Fatal(ended)
	}
	if shown := f.screen.String(); !strings.Contains(shown, "hello") || strings.ContainsAny(shown, "\x1b\x07") {
		t.Fatalf("the terminal shows %q", shown)
	}
	if start := f.received("turn/start"); len(start) != 1 || start[0]["effort"] != "low" || start[0]["clientUserMessageId"] != "m" {
		t.Fatal(start)
	}
}

// One table for all that an agent can ask: what the person sees, what Codex
// gets, and that a second or an unfit answer changes nothing.
func TestQuestionMarkerSpansAllOpenForms(t *testing.T) {
	var marks []bool
	r := &runner{Member: Member{Screen: &lockedBuffer{}, Waiting: func(open bool) error {
		marks = append(marks, open)
		return nil
	}}, changed: make(chan struct{})}
	for _, id := range []string{"a", "b"} {
		r.take(Event{Kind: EventQuestionOpened, ID: id, Question: &core.ProviderForm{}})
	}
	r.take(Event{Kind: EventQuestionGone, ID: "a"})
	r.take(Event{Kind: EventQuestionGone, ID: "a"})
	if !slices.Equal(marks, []bool{true}) {
		t.Fatalf("while b waits: %v", marks)
	}
	r.take(Event{Kind: EventQuestionGone, ID: "b"})
	if !slices.Equal(marks, []bool{true, false}) {
		t.Fatalf("after both: %v", marks)
	}
}

func TestQuestionsAreAnsweredOnce(t *testing.T) {
	yes, no := new(true), new(false)
	for _, tc := range []struct {
		say    string
		check  func(core.ProviderForm) bool
		unfit  core.FormAnswer
		answer core.FormAnswer
		want   string
	}{
		{"command", func(form core.ProviderForm) bool {
			return form.Kind == core.FormPermission && *form.Tool.Command == "/bin/zsh -lc 'touch x'" && *form.Tool.Folder == "/work" && *form.Tool.Reason == "May I?"
		}, core.FormAnswer{}, core.FormAnswer{Decision: yes}, `{"decision":"accept"}`},
		{"files", func(form core.ProviderForm) bool {
			return form.Kind == core.FormPermission && len(form.Tool.Files) == 1 && form.Tool.Files[0] == core.FormFileChange{Path: "/work/note.txt", Change: "add", Diff: "hello\n"}
		}, core.FormAnswer{}, core.FormAnswer{Decision: no}, `{"decision":"decline"}`},
		{"question", func(form core.ProviderForm) bool {
			return form.Kind == core.FormQuestion && form.Questions[0].Text == "Which?" && form.Questions[0].FreeText && form.Questions[0].Options[1].Label == "Green"
		}, core.FormAnswer{Questions: []core.FormQuestionAnswer{{Picks: []uint64{2}}}},
			core.FormAnswer{Questions: []core.FormQuestionAnswer{{Picks: []uint64{1}}}}, `{"answers":{"color":{"answers":["Green"]}}}`},
		{"form", func(form core.ProviderForm) bool {
			return form.Kind == core.FormFields && len(form.Fields) == 2 && form.Fields[0].Required && form.Fields[1].Type == core.FormFieldChoice
		}, core.FormAnswer{Values: map[string]any{"count": 1.5}},
			core.FormAnswer{Values: map[string]any{"count": 2.0, "size": "big"}}, `{"action":"accept","content":{"count":2,"size":"big"}}`},
		{"tool", func(form core.ProviderForm) bool {
			return form.Kind == core.FormPermission && form.Tool.Name == "trial.write_note" && *form.Tool.Command == `{"text":"hi"}`
		}, core.FormAnswer{}, core.FormAnswer{Decision: no}, `{"action":"decline"}`},
	} {
		t.Run(tc.say, func(t *testing.T) {
			f := newFixture(t, "trusted")
			f.serve()
			f.say(tc.say, false)
			opened := f.until(EventQuestionOpened)
			if !tc.check(*opened.Question) {
				t.Fatalf("shown: %+v", opened.Question)
			}
			stream, err := ReadStream(f.ctx, f.root, testPane, f.cursor, 0)
			if err != nil || len(stream.Questions) != 1 || stream.Questions[0].ID != opened.ID || !stream.Working {
				t.Fatalf("%+v, %v", stream, err)
			}
			var refused *Refusal
			if err := Answer(f.ctx, f.root, testPane, opened.ID, tc.unfit); !errors.As(err, &refused) || refused.Kind != RefusedUnfit {
				t.Fatalf("unfit answer: %v", err)
			}
			if got := f.received(""); got != nil {
				t.Fatalf("an unfit answer went out: %v", got)
			}
			// Two at once: exactly one goes through.
			results := make(chan error, 2)
			for range 2 {
				go func() { results <- Answer(f.ctx, f.root, testPane, opened.ID, tc.answer) }()
			}
			one, two := <-results, <-results
			if one == nil {
				one, two = two, one
			}
			if two != nil || !errors.As(one, &refused) || refused.Kind != RefusedGone {
				t.Fatalf("two answers: %v and %v", two, one)
			}
			gone := f.until(EventQuestionGone)
			if gone.State != "answered" || fmt.Sprintf("%+v", gone.Answer) != fmt.Sprintf("%+v", given(tc.answer)) {
				t.Fatalf("told %+v", gone)
			}
			f.until(EventTurnEnded)
			got := f.received("")
			var want map[string]any
			if err := json.Unmarshal([]byte(tc.want), &want); err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || fmt.Sprint(got[0]) != fmt.Sprint(want) {
				t.Fatalf("Codex got %v, want %v", got, want)
			}
		})
	}
}

func TestAnAgentCannotAnswer(t *testing.T) {
	for _, tc := range []struct {
		name  string
		below bool
		err   error
	}{{"below an agent", true, nil}, {"the look is impossible", false, errors.New("no table")}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, "trusted")
			var looked int
			f.below = func(_ context.Context, pid int) (bool, error) {
				looked = pid
				return tc.below, tc.err
			}
			f.serve()
			f.say("command", false)
			opened := f.until(EventQuestionOpened)
			var refused *Refusal
			err := Answer(f.ctx, f.root, testPane, opened.ID, core.FormAnswer{Decision: new(true)})
			if !errors.As(err, &refused) || refused.Kind != RefusedAgent || refused.Reason == "" || looked != os.Getpid() {
				t.Fatalf("%v, looked at %d", err, looked)
			}
			if got := f.received(""); got != nil {
				t.Fatalf("Codex got %v", got)
			}
			stream, err := ReadStream(f.ctx, f.root, testPane, 0, 0)
			if err != nil || len(stream.Questions) != 1 {
				t.Fatalf("the question is gone: %+v, %v", stream, err)
			}
		})
	}
}

func TestAMessageJoinsWaitsOrBeginsATurn(t *testing.T) {
	f := newFixture(t, "trusted")
	f.serve()
	f.say("command", false)
	opened := f.until(EventQuestionOpened)
	f.say("more", false)
	f.say("later", true)
	if len(f.received("turn/steer")) != 1 || len(f.received("thread/queue/add")) != 1 {
		t.Fatal("a running turn did not take one message now and one later")
	}
	// The turn ends while a message is on its way into it.
	f.say("late", false)
	if len(f.received("turn/start")) != 2 {
		t.Fatal("the late message began no turn")
	}
	if gone := f.until(EventQuestionGone); gone.ID != opened.ID || gone.State != "over" {
		t.Fatal(gone)
	}
}

func TestAnUnknownRequestIsRefusedAndTold(t *testing.T) {
	f := newFixture(t, "trusted")
	f.serve()
	f.say("odd", false)
	if notice := f.until(EventNotice); !strings.Contains(notice.Text, "refused") {
		t.Fatal(notice)
	}
	f.until(EventTurnEnded)
	if got := f.received(""); len(got) != 1 || got[0]["refused"] == nil {
		t.Fatal(got)
	}
}

func TestStreamSaysWhatItNoLongerHas(t *testing.T) {
	r := &runner{Member: Member{Screen: &lockedBuffer{}}, changed: make(chan struct{})}
	for range bufferedEvents + 10 {
		r.take(Event{Kind: EventTextPart, Text: "x"})
	}
	if stream := r.stream(t.Context(), 0, 0); !stream.Missed || len(stream.Events) != streamPage || stream.Events[0].Cursor != 11 {
		t.Fatalf("missed %t, %d events", stream.Missed, len(stream.Events))
	}
	if stream := r.stream(t.Context(), r.cursor-1, 0); stream.Missed || len(stream.Events) != 1 {
		t.Fatalf("%+v", stream)
	}
	if stream := r.stream(t.Context(), r.cursor+5, 0); !stream.Missed || len(stream.Events) == 0 {
		t.Fatalf("a cursor of another runner: %+v", stream)
	}
}

// However large the work is, its event is cut and the cursor goes on.
func TestALargeEventIsCutAndRead(t *testing.T) {
	r := &runner{Member: Member{Screen: &lockedBuffer{}}, changed: make(chan struct{})}
	large := strings.Repeat("\x01", 8<<20)
	for range 3 {
		r.take(Event{Kind: EventWork, Work: &Work{Kind: "files", Output: large, Files: []core.FormFileChange{{Path: "/small", Diff: "x"}, {Path: "/large", Diff: large}}}})
	}
	for after := range uint64(3) {
		stream := r.stream(t.Context(), after, 0)
		if stream.Cursor <= after || jsonBytes(stream) > streamMaximum/2 {
			t.Fatalf("after %d: cursor %d, %d bytes", after, stream.Cursor, jsonBytes(stream))
		}
		if work := stream.Events[0].Work; !work.Cut || len(work.Files) != 1 || !strings.HasSuffix(work.Output, "[cut]") {
			t.Fatalf("cut %t, %d files", work.Cut, len(work.Files))
		}
	}
}

// An answer counts for the size of the event that tells it.
func TestALargeAnswerCountsAsItIsTold(t *testing.T) {
	r := &runner{Member: Member{Screen: &lockedBuffer{}}, changed: make(chan struct{})}
	reason := strings.Repeat("x", answerBytes-100)
	for range 20 {
		r.take(Event{Kind: EventQuestionOpened, ID: "q", Question: &core.ProviderForm{}})
		r.take(Event{Kind: EventQuestionGone, ID: "q", Answer: &Given{Reason: &reason}})
	}
	if r.bytes > bufferedBytes || len(r.events) > 20 {
		t.Fatalf("%d bytes in %d events are kept", r.bytes, len(r.events))
	}
	if stream := r.stream(t.Context(), 0, 0); jsonBytes(stream) > 2*streamBytes {
		t.Fatalf("a page of %d bytes", jsonBytes(stream))
	}
	reason += strings.Repeat("x", 200)
	if err := r.answer(t.Context(), "q", core.FormAnswer{Decision: new(false), Reason: &reason}); !errors.Is(err, ErrAnswerUnfit) {
		t.Fatal(err)
	}
}

// A command is noted with all that it began, whatever group that is in, but
// not what shares the agent's own group.
func TestCommandsAreFoundThroughEveryGroup(t *testing.T) {
	table := processTable{
		rows:     map[int]processRow{10: {10, "codex"}, 11: {10, "mcp"}, 12: {12, "zsh"}, 13: {12, "make"}, 14: {14, "cc"}, 15: {15, "other"}},
		children: map[int][]int{10: {11, 12}, 12: {13}, 13: {14}, 1: {10, 15}},
	}
	if got := table.below([]int{10}, nil); !slices.Equal(got, []int{11, 12, 13, 14}) {
		t.Fatal(got)
	}
	// A number that is another process by now leads nowhere.
	if got := table.below([]int{10}, func(pid int) bool { return pid != 13 }); !slices.Equal(got, []int{11, 12}) {
		t.Fatal(got)
	}
}

// Codex gives its commands groups of their own, so they outlive it. Whatever
// ends first, no command goes on without its agent.
func TestCommandsEndWithTheirAgent(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  func(*fixture)
	}{
		{"the agent is killed", func(f *fixture) { _ = f.agent.child.Process.Kill() }},
		{"the runner is stopped", func(f *fixture) { f.stop() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, "trusted")
			f.serve()
			f.say("run", false)
			pids := f.commandPIDs()
			f.untilNoted(len(pids))
			tc.end(f)
			left := <-f.left
			f.left <- left
			if len(left) != 0 {
				t.Fatalf("left: %v", left)
			}
			for _, pid := range pids {
				if !ended(t, pid) {
					t.Errorf("command %d runs on", pid)
				}
			}
			if _, err := os.Stat(filepath.Join(f.root.Dir, directory, noteName(testPane))); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the note stays: %v", err)
			}
		})
	}
}

// ended is also true of a process that only its living parent still lists.
func ended(t *testing.T, pid int) bool {
	t.Helper()
	seen, err := (runtime.Observer{Process: process.Runner{}}).Observe(t.Context(), pid)
	if err != nil {
		t.Fatal(err)
	}
	return seen.State == runtime.Gone || seen.State == runtime.UnreapedZombie
}

func (f *fixture) commandPIDs() []int {
	f.t.Helper()
	for {
		if body, err := os.ReadFile(f.dir + "/pid"); err == nil {
			pid, err := strconv.Atoi(string(body))
			if err != nil {
				f.t.Fatal(err)
			}
			return []int{pid}
		}
		if f.ctx.Err() != nil {
			f.t.Fatal("no command")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (f *fixture) untilNoted(count int) {
	f.t.Helper()
	for {
		body, _ := os.ReadFile(filepath.Join(f.root.Dir, directory, noteName(testPane)))
		var noted []Command
		if json.Unmarshal(body, &noted) == nil && len(noted) >= count {
			return
		}
		if f.ctx.Err() != nil {
			f.t.Fatalf("noted: %s", body)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The runner itself was killed: the next one finds its note. A process that
// has a noted number by now, but is another one, stays.
func TestTheNextStartEndsWhatADeadRunnerLeft(t *testing.T) {
	f := newFixture(t, "trusted")
	f.serve()
	f.say("run", false)
	pids := f.commandPIDs()
	f.untilNoted(len(pids))
	note := filepath.Join(f.root.Dir, directory, noteName(testPane))
	body, err := os.ReadFile(note)
	if err != nil {
		t.Fatal(err)
	}
	var noted []Command
	if err := json.Unmarshal(body, &noted); err != nil {
		t.Fatal(err)
	}
	reused := noted[0]
	reused.PID = os.Getpid()
	other := home.Root{Dir: shortDir(t)}
	if err := os.Mkdir(filepath.Join(other.Dir, directory), 0700); err != nil {
		t.Fatal(err)
	}
	body, _ = json.Marshal(append(noted, reused))
	if err := os.WriteFile(filepath.Join(other.Dir, directory, noteName(testPane)), body, 0600); err != nil {
		t.Fatal(err)
	}
	left, err := EndLeftCommands(f.ctx, other, testPane, runtime.Observer{Process: process.Runner{}})
	if err != nil || len(left) != 0 {
		t.Fatal(left, err)
	}
	for _, pid := range pids {
		if !ended(t, pid) {
			t.Errorf("command %d runs on", pid)
		}
	}
	if left, err := EndLeftCommands(f.ctx, home.Root{Dir: shortDir(t)}, testPane, runtime.Observer{Process: process.Runner{}}); left != nil || err != nil {
		t.Fatal(left, err)
	}
}

func TestRunnerKeepsOnlyTheAnswerToItsTurn(t *testing.T) {
	for _, state := range []string{"done", "failed", "interrupted"} {
		var report turnReport
		accept := func(e Event, want bool, text string) {
			t.Helper()
			got, ok := report.observe(e)
			if ok != want || got.Text != text || (ok && got.ID != "one") {
				t.Fatalf("%+v => %+v %v", e, got, ok)
			}
		}
		accept(Event{Kind: EventTurnStarted, ID: "one"}, true, "")
		accept(Event{Kind: EventMessage, turn: "old", Text: "old"}, false, "")
		accept(Event{Kind: EventMessage, turn: "one", Text: "ask"}, true, "ask")
		accept(Event{Kind: EventTurnStarted, ID: "one"}, false, "")
		accept(Event{Kind: EventMessage, turn: "one", Text: "steer"}, false, "")
		accept(Event{Kind: EventText, turn: "one", phase: "final_answer", Text: "answer"}, false, "")
		accept(Event{Kind: EventText, turn: "one", phase: "commentary", Text: "thinking"}, false, "")
		accept(Event{Kind: EventText, turn: "old", phase: "final_answer", Text: "old"}, false, "")
		accept(Event{Kind: EventTurnEnded, ID: "old", State: "done"}, false, "")
		end := Event{Kind: EventTurnEnded, ID: "one", State: state, Text: "error"}
		want := ""
		if state == "done" {
			want = "answer"
		}
		accept(end, true, want)
		accept(end, false, "")
	}
}

func TestInterruptedTurnShowsItsSurvivingCommand(t *testing.T) {
	f := newFixture(t, "trusted")
	f.serve()
	f.say("run", false)
	pid := f.commandPIDs()[0]
	f.untilNoted(1)
	if err := Interrupt(f.ctx, f.root, testPane); err != nil {
		t.Fatal(err)
	}
	f.until(EventTurnEnded)
	s, err := ReadStream(f.ctx, f.root, testPane, 0, 0)
	if err != nil || ended(t, pid) || s.Working || s.Wait == nil || !strings.Contains(s.Wait.Line, "still running") {
		t.Fatalf("after interrupt: %+v, %v", s, err)
	}
	if !strings.Contains(s.Wait.Line, strconv.Itoa(pid)) {
		t.Fatal(s.Wait.Line)
	}
	if outcome, err := Send(f.ctx, f.root, testPane, Message{ID: "finish", Text: "finish-sleep"}); outcome != OutcomeAccepted || err != nil {
		t.Fatal(outcome, err)
	}
	f.until(EventTurnEnded)
	for s.Wait != nil {
		s, err = ReadStream(f.ctx, f.root, testPane, s.Cursor, time.Second)
		if err != nil {
			t.Fatal(err)
		}
	}
	if !ended(t, pid) {
		t.Fatal("warning cleared before the command ended")
	}
}

func TestReviewerFromTrustedLayers(t *testing.T) {
	for _, tc := range []struct{ source, own, want string }{
		{"system", "", "guardian_subagent"}, {"mdm", "", "guardian_subagent"}, {"enterpriseManaged", "", "guardian_subagent"}, {"user", "", "guardian_subagent"}, {"project", "", "user"}, {"sessionFlags", "", "user"}, {"user", "user", "user"}, {"project", "auto_review", "auto_review"}, {"disabled", "", "user"},
	} {
		t.Run(tc.source+tc.own, func(t *testing.T) {
			f := newFixture(t, "trusted")
			source := tc.source
			if source == "disabled" {
				source = "user"
			}
			layer := map[string]any{"name": map[string]string{"type": source}, "config": map[string]string{"approvals_reviewer": "guardian_subagent"}}
			if tc.source == "disabled" {
				layer["disabledReason"] = "ignored"
			}
			cfg := map[string]any{"approvals_reviewer": "guardian_subagent", "layers": []any{layer, map[string]any{"name": map[string]string{"type": "user"}, "config": map[string]any{"projects": map[string]any{f.folder: map[string]string{"trust_level": "trusted"}}}}}}
			body, _ := json.Marshal(cfg)
			f.write("config.json", string(body))
			if _, err := f.agent.Open(f.ctx, Start{Folder: f.folder, Reviewer: tc.own, Conversation: "thread-9"}); err != nil {
				t.Fatal(err)
			}
			got := f.received("thread/resume")
			if len(got) != 1 || got[0]["approvalsReviewer"] != tc.want || f.agent.reviewer != tc.want {
				t.Fatal(got)
			}
		})
	}
}

func TestCodexConfirmsTheReviewer(t *testing.T) {
	for _, method := range []string{"thread/start", "thread/resume"} {
		for _, tc := range []struct {
			want, got string
			ok        bool
		}{
			{"user", "", false}, {"user", "unknown", false}, {"user", "auto_review", false}, {"guardian_subagent", "user", false}, {"auto_review", "unknown", false},
			{"auto_review", "guardian_subagent", true}, {"guardian_subagent", "auto_review", true},
		} {
			t.Run(method+"/"+tc.want+"/"+tc.got, func(t *testing.T) {
				f := newFixture(t, "trusted")
				f.write("reviewer", tc.got)
				start := Start{Folder: f.folder, Reviewer: tc.want}
				if method == "thread/resume" {
					start.Conversation = "thread-9"
				}
				id, err := f.agent.Open(f.ctx, start)
				if tc.ok {
					if err != nil || id == "" || f.agent.Reviewer() != tc.got {
						t.Fatal(id, err, f.agent.Reviewer())
					}
				} else if err == nil || !strings.Contains(err.Error(), "approval reviewer") || id != "" || f.agent.Reviewer() != "" || len(f.received("turn/start")) != 0 {
					t.Fatalf("thread %q, %v", id, err)
				}
			})
		}
	}
}

func TestAutomaticReviewLeavesTheQuestionForThePerson(t *testing.T) {
	for _, status := range []string{"denied", "timedOut", "aborted", "unknown"} {
		t.Run(status, func(t *testing.T) {
			f := newFixture(t, "trusted")
			f.write("config.json", `{"approvals_reviewer":"auto_review","projects":{`+strconv.Quote(f.folder)+`:{"trust_level":"trusted"}}}`)
			f.serve()
			f.say("review "+status, false)
			f.until(EventQuestionOpened)
			s, err := ReadStream(f.ctx, f.root, testPane, 0, 0)
			if err != nil || len(s.Questions) != 1 || s.Questions[0].Form.Kind != core.FormPermission {
				t.Fatal(s, err)
			}
			if err := Interrupt(f.ctx, f.root, testPane); err != nil {
				t.Fatal(err)
			}
			f.until(EventTurnEnded)
			if replies := f.received(""); len(replies) != 0 {
				t.Fatalf("answered the request: %v", replies)
			}
		})
	}
}
