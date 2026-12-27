//go:build darwin || linux

package headless

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/privatedir"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	// As short as the terminals' own "pty": a socket's path has a small limit.
	directory = "run"

	// What the board can still read. An older cursor is told so, and the
	// conversation itself is read from the provider's own files.
	bufferedEvents = 4096
	bufferedBytes  = 4 << 20
	streamPage     = 512
	streamBytes    = 1 << 20
	streamWait     = 20 * time.Second

	// Bounds of what is said in JSON. With them the largest answer to a client
	// stays far below streamMaximum.
	eventBytes        = 1 << 20
	eventText         = 128 << 10
	eventFiles        = 512
	questionBytes     = 1 << 20
	openQuestionBytes = 4 << 20
	answerBytes       = 512 << 10

	requestLimit = 2 << 20
	requestWait  = 5 * time.Second
	clientLimit  = 32

	commandLook = 500 * time.Millisecond
	// restLimit is how long a runner takes nothing new before a planned stop.
	restLimit = 45 * time.Second
	// beginLimit is how long a taken message may need to begin its turn.
	beginLimit = 30 * time.Second
)

type request struct {
	Do       string           `json:"do"` // send, interrupt, answer, stream, questions, rest
	Message  *Message         `json:"message,omitempty"`
	Question string           `json:"question,omitempty"`
	Answer   *core.FormAnswer `json:"answer,omitempty"`
	After    uint64           `json:"after,omitempty"`
	WaitMs   uint64           `json:"waitMs,omitempty"`
}

// Refusals of a runner.
const (
	RefusedAgent = "agent"      // an agent asked for what only the person may do
	RefusedGone  = "gone"       // the question is no longer open
	RefusedUnfit = "unfit"      // the answer does not fit the question
	RefusedOther = "refused"    // the provider said no
	RefusedLost  = "uncertain"  // the provider said nothing
	RefusedBusy  = "busy"       // a turn runs, or something waits for one
	RefusedWrong = "badRequest" // not a request of this protocol
)

type response struct {
	Refused string  `json:"refused,omitempty"`
	Reason  string  `json:"reason,omitempty"`
	Outcome Outcome `json:"outcome,omitempty"`
	Stream  *Stream `json:"stream,omitempty"`
}

// Stream is what happened after a cursor, and how things stand now.
type Stream struct {
	Reviewer string `json:"approvalsReviewer,omitempty"`
	Wait     *Wait  `json:"wait,omitempty"`
	// Run changes with each runner, whose cursors begin anew.
	Run          string  `json:"run"`
	Conversation string  `json:"conversation"`
	Working      bool    `json:"working"`
	Events       []Event `json:"events"`
	Cursor       uint64  `json:"cursor"`
	// Missed: events before the first one here are no longer kept.
	Missed    bool       `json:"missed"`
	Questions []Question `json:"questions"`
}

type Question struct {
	// ID is TMT's own, and never comes back for another question.
	ID       string            `json:"id"`
	OpenedMs uint64            `json:"openedMs"`
	Form     core.ProviderForm `json:"form"`
	asked    string            // the adapter's ID
}

// Member is the agent that a runner keeps, and for whom.
type Member struct {
	Reviewer     string
	Root         home.Root
	Pane         string
	Agent        Agent // open already
	Conversation string
	Observer     runtime.Observer
	Screen       io.Writer
	// BelowAgent says whether an agent is above a process that answers.
	BelowAgent func(ctx context.Context, pid int) (bool, error)
	// ObserveTurn reports the provider turn before publishing its state.
	ObserveTurn func(Event) error
	TurnEnded   func()
	// Waiting records only the first open and last close, never form contents.
	Waiting func(bool) error
}

type runner struct {
	Member
	run string
	dir *privatedir.Dir

	mu        sync.Mutex
	events    []keptEvent
	bytes     int
	cursor    uint64
	working   bool
	turns     uint64    // counts the beginnings
	begins    time.Time // until then a message that was taken may begin its turn
	sending   int
	rests     time.Time // until then nothing new is taken
	last      reason
	problems  []reason
	running   []reason
	questions []Question
	changed   chan struct{} // closed and replaced with each event

	commands commandLog
}

type keptEvent struct {
	Event
	bytes int
}

// Serve runs until the agent ends or ctx does, and returns the commands of
// the agent that it could not end.
func Serve(ctx context.Context, member Member) ([]Command, error) {
	agent, pane := member.Agent, member.Pane
	dir, err := privatedir.Open(member.Root.Dir, directory, true)
	if err != nil {
		agent.Stop()
		return nil, err
	}
	defer dir.Close()
	path := SocketPath(member.Root, pane)
	// The built-in terminal's lock admits one runner, so what lies here is a
	// dead one's.
	if err := dir.Remove(filepath.Base(path)); err != nil && !errors.Is(err, os.ErrNotExist) {
		agent.Stop()
		return nil, err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		agent.Stop()
		return nil, err
	}
	if err := os.Chmod(path, 0600); err != nil {
		_ = listener.Close()
		agent.Stop()
		return nil, err
	}
	runner := &runner{Member: member, run: newID(), dir: dir, changed: make(chan struct{})}
	serving, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	workers.Go(func() { runner.accept(serving, listener, &workers) })
	stopped := make(chan struct{})
	workers.Go(func() {
		defer close(stopped)
		<-serving.Done()
		// The turn ends first, so that the provider ends its own commands.
		bounded, done := context.WithTimeout(context.WithoutCancel(ctx), codexStopGrace)
		_ = agent.Interrupt(bounded)
		done()
		agent.Stop()
	})
	runner.commands = commandLog{observer: member.Observer, dir: dir, pane: pane, agent: agent.Process()}
	look := time.NewTicker(commandLook)
	defer look.Stop()
	runner.watch(ctx, look.C)
	cancel()
	_ = listener.Close()
	<-stopped
	workers.Wait()
	ending, done := context.WithTimeout(context.WithoutCancel(ctx), 3*commandGrace)
	defer done()
	left := endCommands(ending, member.Observer, runner.commands.known)
	return left, writeCommands(dir, pane, left)
}

// SocketPath is where a member's runner listens.
func SocketPath(root home.Root, pane string) string {
	return filepath.Join(root.Dir, directory, pane+".sock")
}

// EndLeftCommands ends what a dead runner of this pane left behind, and
// returns what it could not end.
func EndLeftCommands(ctx context.Context, root home.Root, pane string, observer runtime.Observer) ([]Command, error) {
	dir, err := privatedir.Open(root.Dir, directory, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	commands, err := readCommands(dir, pane)
	if err != nil {
		return nil, err
	}
	left := endCommands(ctx, observer, commands)
	return left, writeCommands(dir, pane, left)
}

// A turn may include commentary, tool output and later steering. Only
// the first provider-confirmed input and an explicit final answer belong
// to the matching request. Never put this second copy into the stream.
type turnReport struct {
	id, final string
	received  bool
}

func (t *turnReport) observe(e Event) (Event, bool) {
	switch e.Kind {
	case EventTurnStarted:
		if e.ID == "" || e.ID == t.id {
			return Event{}, false
		}
		*t = turnReport{id: e.ID}
	case EventMessage:
		if t.received || e.turn == "" || e.turn != t.id {
			return Event{}, false
		}
		t.received = true
		e.ID = t.id
	case EventText:
		if e.turn != "" && e.turn == t.id && e.phase == "final_answer" {
			t.final = e.Text
		}
		return Event{}, false
	case EventTurnEnded:
		if e.ID == "" || e.ID != t.id {
			return Event{}, false
		}
		e.Text = ""
		if e.State == "done" && t.received {
			e.Text = t.final
		}
		*t = turnReport{}
	default:
		return Event{}, false
	}
	return e, true
}

// watch takes the agent's events until it ends. While a turn runs it also
// notes the commands below the agent.
func (r *runner) watch(ctx context.Context, look <-chan time.Time) {
	var report turnReport
	var before []Command
	stop := ctx.Done()
	for {
		select {
		case event, open := <-r.Agent.Events():
			if !open {
				return
			}
			if observation, ok := report.observe(event); ok && r.ObserveTurn != nil {
				if err := r.ObserveTurn(observation); err != nil {
					r.take(Event{Kind: EventNotice, AtMs: event.AtMs, Text: err.Error()})
				}
			}
			if event.Kind == EventTurnStarted {
				before = slices.Clone(r.commands.known)
			}
			if event.Kind == EventTurnEnded && event.State == "interrupted" {
				r.noteCommands(ctx)
				r.commands.interrupted(before)
				r.reportSurvivors()
			}
			r.take(event)
			if event.Kind == EventTurnEnded && r.TurnEnded != nil {
				r.TurnEnded()
			}
			if event.Kind == EventWork && event.Work != nil && event.Work.Kind == "command" {
				r.noteCommands(ctx)
			}
		case <-look:
			if a, ok := r.Agent.(interface{ changedExecutable() bool }); ok && a.changedExecutable() {
				r.take(Event{Kind: EventNotice, cause: "updated", ID: "executable", Text: "The installed tool changed. Restart or continue in a terminal.", AtMs: uint64(time.Now().UnixMilli())})
			}
			if r.busy() {
				r.noteCommands(ctx)
			}
		case <-stop:
			stop = nil // The agent is being ended; its last events still come.
		}
	}
}

func (r *runner) busy() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.working || len(r.commands.known) != 0 || r.commands.unwritten
}

func (r *runner) noteCommands(ctx context.Context) {
	if failed := r.commands.look(ctx); failed != "" {
		r.take(Event{Kind: EventNotice, AtMs: uint64(time.Now().UnixMilli()), Text: failed})
	}
	r.reportSurvivors()
}

// Only watch changes the command log. Publish a change through the normal
// event path so a waiting reader also learns when the last command exits.
func (r *runner) reportSurvivors() {
	left := r.commands.survivors
	if len(left) == r.commands.reported {
		return
	}
	r.commands.reported = len(left)
	e := Event{Kind: EventNotice, ID: "after-interrupt", cause: "resolved", AtMs: uint64(time.Now().UnixMilli())}
	if len(left) != 0 {
		e.cause = "command"
		e.Text = fmt.Sprintf("The turn stopped. %s (PID %d) is still running.", plain(left[0].Name), left[0].PID)
		if len(left) > 1 {
			e.Text = fmt.Sprintf("The turn stopped. %d processes are still running, including %s (PID %d).", len(left), plain(left[0].Name), left[0].PID)
		}
	}
	r.take(e)
}

func (r *runner) take(event Event) {
	// The event reader is the only writer of questions. Record the transition
	// before publishing it, without holding the stream lock over storage I/O.
	if r.Waiting != nil {
		opening := event.Kind == EventQuestionOpened && len(r.questions) == 0
		closing := event.Kind == EventQuestionGone && len(r.questions) == 1 && r.questions[0].asked == event.ID
		if (opening || closing) && r.Waiting(opening) != nil {
			r.take(Event{Kind: EventNotice, AtMs: event.AtMs, Text: "Could not save whether a question was waiting. After a restart, check the conversation."})
		}
	}
	r.mu.Lock()
	if event.cause == "mcpFailed" {
		if at := r.problemIndex(event.ID); at >= 0 && (r.problems[at].kind == "mcpFailed" || r.problems[at].kind == "mcpNotice") {
			r.mu.Unlock()
			return
		}
	}
	if event.cause == "resolved" && r.problemIndex(event.ID) < 0 {
		r.mu.Unlock()
		return
	}
	if event.cause == "resolved" {
		event.Text = "The earlier wait has cleared."
	}
	r.observe(event)
	r.cursor++
	event.Cursor = r.cursor
	switch event.Kind {
	case EventTurnStarted:
		r.working, r.begins = true, time.Time{}
		r.turns++
	case EventTurnEnded:
		r.working = false
	case EventQuestionOpened:
		asked := event.ID
		event.ID = newID()
		r.questions = append(r.questions, Question{ID: event.ID, OpenedMs: event.AtMs, Form: *event.Question, asked: asked})
	case EventQuestionGone:
		at := slices.IndexFunc(r.questions, func(open Question) bool { return open.asked == event.ID })
		if at < 0 {
			break
		}
		event.ID, event.State = r.questions[at].ID, "over"
		if event.Answer != nil {
			event.State = "answered"
		}
		r.questions = slices.Delete(r.questions, at, at+1)
	}
	// Only now it is what a reader gets.
	event, size := fitted(event)
	r.events = append(r.events, keptEvent{event, size})
	r.bytes += size
	for len(r.events) > bufferedEvents || r.bytes > bufferedBytes && len(r.events) > 1 {
		r.bytes -= r.events[0].bytes
		r.events = r.events[1:]
	}
	close(r.changed)
	r.changed = make(chan struct{})
	r.mu.Unlock()
	if line := screenLine(event); line != "" {
		_, _ = fmt.Fprintln(r.Screen, line)
	}
}

func jsonBytes(value any) int {
	body, err := output.Marshal(value)
	if err != nil {
		return streamMaximum
	}
	return len(body)
}

// fitted cuts an event that no reader could take. A question and an answer are
// never cut: one that is too large is refused.
func fitted(event Event) (Event, int) {
	size := jsonBytes(event)
	if size <= eventBytes || event.Question != nil {
		return event, size
	}
	cut := func(text string) string {
		if len(text) <= eventText {
			return text
		}
		return strings.ToValidUTF8(text[:eventText], "") + "\n[cut]"
	}
	event.Text = cut(event.Text)
	if event.Work != nil {
		work := *event.Work
		work.Title, work.Command, work.Output, work.Cut = cut(work.Title), cut(work.Command), cut(work.Output), true
		work.Files = slices.Clone(work.Files[:min(len(work.Files), eventFiles)])
		left := eventText
		for i := range work.Files {
			if left -= len(work.Files[i].Diff) + len(work.Files[i].Path); left < 0 {
				work.Files = work.Files[:i]
				break
			}
		}
		event.Work = &work
	}
	return event, jsonBytes(event)
}

// screenLine is what the member's terminal shows. It is a view: the text is
// the agent's, so nothing in it may steer the terminal.
func screenLine(event Event) string {
	var line string
	switch event.Kind {
	case EventMessage:
		line = "› " + event.Text
	case EventText:
		line = event.Text
	case EventWork:
		if event.State == "running" {
			return ""
		}
		line = "• " + event.Work.Title + " (" + event.State + ")"
	case EventQuestionOpened:
		line = "? It waits for an answer. Answer on the board: tmt ops"
	case EventNotice:
		line = "! " + event.Text
	case EventTurnEnded:
		if event.State == "done" {
			return ""
		}
		line = "! The turn " + event.State + ". " + event.Text
	}
	return ptyprotocol.SanitizeOutput([]byte(line))
}

func (r *runner) stream(ctx context.Context, after uint64, wait time.Duration) *Stream {
	timer := time.NewTimer(min(wait, streamWait))
	defer timer.Stop()
	for {
		r.mu.Lock()
		stream := &Stream{Reviewer: r.Reviewer, Wait: r.wait(), Run: r.run, Conversation: r.Conversation, Working: r.inTurn(), Cursor: after,
			Events: []Event{}, Questions: append([]Question{}, r.questions...)}
		if after > r.cursor {
			// A cursor of another runner: begin anew.
			after, stream.Cursor, stream.Missed = 0, 0, true
		}
		if len(r.events) != 0 && r.events[0].Cursor > after+1 {
			stream.Missed = true
		}
		size := 0
		for _, event := range r.events {
			if event.Cursor <= after {
				continue
			}
			size += event.bytes
			if len(stream.Events) == streamPage || size > streamBytes && len(stream.Events) != 0 {
				break
			}
			stream.Events, stream.Cursor = append(stream.Events, event.Event), event.Cursor
		}
		changed := r.changed
		r.mu.Unlock()
		if len(stream.Events) != 0 || stream.Missed {
			return stream
		}
		select {
		case <-changed:
		case <-timer.C:
			return stream
		case <-ctx.Done():
			return stream
		}
	}
}

func (r *runner) accept(ctx context.Context, listener *net.UnixListener, workers *sync.WaitGroup) {
	slots := make(chan struct{}, clientLimit)
	for {
		client, err := listener.AcceptUnix()
		if err != nil {
			return
		}
		select {
		case slots <- struct{}{}:
		default:
			_ = client.Close()
			continue
		}
		workers.Go(func() {
			defer func() { <-slots }()
			defer client.Close()
			stop := context.AfterFunc(ctx, func() { _ = client.Close() })
			defer stop()
			r.serve(ctx, client)
		})
	}
}

func (r *runner) serve(ctx context.Context, client *net.UnixConn) {
	uid, pid, err := sys.UnixPeer(client)
	if err != nil || uid != uint32(os.Geteuid()) {
		return
	}
	_ = client.SetReadDeadline(time.Now().Add(requestWait))
	line, err := bufio.NewReader(io.LimitReader(client, requestLimit)).ReadBytes('\n')
	if err != nil {
		return
	}
	var asked request
	answer := response{Refused: RefusedWrong}
	if json.Unmarshal(line, &asked) == nil {
		answer = r.do(ctx, asked, pid)
	}
	body, err := output.Marshal(answer)
	if err != nil {
		return
	}
	_ = client.SetWriteDeadline(time.Now().Add(requestWait))
	_, _ = client.Write(append(body, '\n'))
}

func (r *runner) do(ctx context.Context, asked request, peer int) response {
	switch {
	case asked.Do == "send" && asked.Message != nil && asked.Message.ID != "" && strings.TrimSpace(asked.Message.Text) != "":
		outcome, err := r.send(ctx, *asked.Message)
		answer := response{Outcome: outcome}
		if err != nil {
			answer.Reason = err.Error()
		}
		return answer
	case asked.Do == "interrupt":
		return refusal(r.Agent.Interrupt(ctx))
	case asked.Do == "answer" && asked.Question != "" && asked.Answer != nil:
		// The board is not the guard: here nobody comes past.
		if below, err := r.BelowAgent(ctx, peer); err != nil {
			return response{Refused: RefusedAgent, Reason: "TMT could not see which program answers"}
		} else if below {
			return response{Refused: RefusedAgent, Reason: "an agent's program asked for it"}
		}
		return refusal(r.answer(ctx, asked.Question, *asked.Answer))
	case asked.Do == "rest":
		return r.rest()
	case asked.Do == "questions":
		r.mu.Lock()
		defer r.mu.Unlock()
		return response{Stream: &Stream{Reviewer: r.Reviewer, Wait: r.wait(), Run: r.run, Conversation: r.Conversation, Working: r.inTurn(), Cursor: r.cursor,
			Events: []Event{}, Questions: append([]Question{}, r.questions...)}}
	case asked.Do == "stream":
		return response{Stream: r.stream(ctx, asked.After, time.Duration(min(asked.WaitMs, uint64(streamWait.Milliseconds())))*time.Millisecond)}
	}
	return response{Refused: RefusedWrong}
}

var errResting = errors.New("this member is about to be restarted; send it again in a moment")

func (r *runner) send(ctx context.Context, message Message) (Outcome, error) {
	r.mu.Lock()
	if time.Now().Before(r.rests) {
		r.mu.Unlock()
		return OutcomeRefused, errResting
	}
	r.sending++
	turns := r.turns
	r.mu.Unlock()
	outcome, err := r.Agent.Send(ctx, message)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sending--
	// The turn that a taken message begins is told a moment later.
	if outcome != OutcomeRefused && r.turns == turns && (message.After || !r.working) {
		r.begins = time.Now().Add(beginLimit)
	}
	return outcome, err
}

// inTurn: a turn runs, or a message that was taken is about to begin one.
func (r *runner) inTurn() bool {
	return r.working || r.sending != 0 || len(r.questions) != 0 || time.Now().Before(r.begins)
}

// rest takes nothing new for a while, so that a stop meets no turn. It is
// refused in a turn, and ends by itself when no stop comes.
func (r *runner) rest() response {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.inTurn() {
		return response{Refused: RefusedBusy, Reason: "a turn is running"}
	}
	r.rests = time.Now().Add(restLimit)
	return response{}
}

func (r *runner) answer(ctx context.Context, id string, answer core.FormAnswer) error {
	if jsonBytes(given(answer)) > answerBytes {
		return fmt.Errorf("%w: it is too large", ErrAnswerUnfit)
	}
	r.mu.Lock()
	at := slices.IndexFunc(r.questions, func(open Question) bool { return open.ID == id })
	asked := ""
	if at >= 0 {
		asked = r.questions[at].asked
	}
	r.mu.Unlock()
	if at < 0 {
		return ErrQuestionGone
	}
	return r.Agent.Answer(ctx, asked, answer)
}

// newID is a UUID, as every reference that a client sends back has to be.
func newID() string {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	raw[6], raw[8] = raw[6]&0x0f|0x40, raw[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", raw[:4], raw[4:6], raw[6:8], raw[8:10], raw[10:])
}

func refusal(err error) response {
	switch {
	case err == nil:
		return response{}
	case errors.Is(err, ErrQuestionGone):
		return response{Refused: RefusedGone, Reason: err.Error()}
	case errors.Is(err, ErrAnswerUnfit):
		return response{Refused: RefusedUnfit, Reason: err.Error()}
	case errors.Is(err, errNoReply):
		return response{Refused: RefusedLost, Reason: err.Error()}
	}
	return response{Refused: RefusedOther, Reason: err.Error()}
}
