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

	requestLimit = 2 << 20
	requestWait  = 5 * time.Second
	clientLimit  = 32

	commandLook = 500 * time.Millisecond
)

type request struct {
	Do       string           `json:"do"` // send, interrupt, answer, stream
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
	asked    string            // the provider's ID
	answered bool
}

// Member is the agent that a runner keeps, and for whom.
type Member struct {
	Root         home.Root
	Pane         string
	Agent        Agent // open already
	Conversation string
	Observer     runtime.Observer
	Screen       io.Writer
	// BelowAgent says whether an agent is above a process that answers.
	BelowAgent func(ctx context.Context, pid int) (bool, error)
}

type runner struct {
	Member
	run string
	dir *privatedir.Dir

	mu        sync.Mutex
	events    []Event
	bytes     int
	cursor    uint64
	working   bool
	questions []Question
	changed   chan struct{} // closed and replaced with each event
	commands  []Command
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
	look := time.NewTicker(commandLook)
	defer look.Stop()
	runner.watch(ctx, look.C)
	cancel()
	_ = listener.Close()
	<-stopped
	workers.Wait()
	ending, done := context.WithTimeout(context.WithoutCancel(ctx), 3*commandGrace)
	defer done()
	left := endCommands(ending, member.Observer, runner.commands)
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

// watch takes the agent's events until it ends. While a turn runs it also
// notes the commands below the agent.
func (r *runner) watch(ctx context.Context, look <-chan time.Time) {
	stop := ctx.Done()
	for {
		select {
		case event, open := <-r.Agent.Events():
			if !open {
				return
			}
			r.take(event)
			if event.Kind == EventWork && event.Work != nil && event.Work.Kind == "command" {
				r.noteCommands(ctx)
			}
		case <-look:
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
	return r.working || len(r.commands) != 0
}

func (r *runner) noteCommands(ctx context.Context) {
	commands, err := commandsOf(ctx, r.Observer, r.Agent.PID())
	if err != nil {
		return // The last note stands.
	}
	r.mu.Lock()
	same := slices.Equal(commands, r.commands)
	r.commands = commands
	r.mu.Unlock()
	if !same {
		_ = writeCommands(r.dir, r.Pane, commands)
	}
}

func (r *runner) take(event Event) {
	r.mu.Lock()
	r.cursor++
	event.Cursor = r.cursor
	switch event.Kind {
	case EventTurnStarted:
		r.working = true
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
		if r.questions[at].answered {
			event.State = "answered"
		}
		r.questions = slices.Delete(r.questions, at, at+1)
	}
	r.events = append(r.events, event)
	r.bytes += eventBytes(event)
	for len(r.events) > bufferedEvents || r.bytes > bufferedBytes && len(r.events) > 1 {
		r.bytes -= eventBytes(r.events[0])
		r.events = r.events[1:]
	}
	close(r.changed)
	r.changed = make(chan struct{})
	r.mu.Unlock()
	if line := screenLine(event); line != "" {
		_, _ = fmt.Fprintln(r.Screen, line)
	}
}

func eventBytes(event Event) int {
	size := 128 + len(event.Text)
	if event.Work != nil {
		size += len(event.Work.Title) + len(event.Work.Command) + len(event.Work.Output)
		for _, file := range event.Work.Files {
			size += len(file.Path) + len(file.Diff)
		}
	}
	return size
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
		stream := &Stream{Run: r.run, Conversation: r.Conversation, Working: r.working, Cursor: after,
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
			size += eventBytes(event)
			if len(stream.Events) == streamPage || size > streamBytes && len(stream.Events) != 0 {
				break
			}
			stream.Events, stream.Cursor = append(stream.Events, event), event.Cursor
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
		outcome, err := r.Agent.Send(ctx, *asked.Message)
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
		if err := r.answer(ctx, asked.Question, *asked.Answer); err != nil {
			return refusal(err)
		}
		if asked.Answer.Reason != nil && strings.TrimSpace(*asked.Answer.Reason) != "" {
			// Codex has no place for the reason in its answer, so it is told
			// in the same turn.
			_, _ = r.Agent.Send(ctx, Message{ID: "answer-" + asked.Question, Text: *asked.Answer.Reason})
		}
		return response{}
	case asked.Do == "questions":
		r.mu.Lock()
		defer r.mu.Unlock()
		return response{Stream: &Stream{Run: r.run, Conversation: r.Conversation, Working: r.working, Cursor: r.cursor,
			Events: []Event{}, Questions: append([]Question{}, r.questions...)}}
	case asked.Do == "stream":
		return response{Stream: r.stream(ctx, asked.After, time.Duration(min(asked.WaitMs, uint64(streamWait.Milliseconds())))*time.Millisecond)}
	}
	return response{Refused: RefusedWrong}
}

// answer marks the question first, for the provider can say that it is gone
// before Answer returns.
func (r *runner) answer(ctx context.Context, id string, answer core.FormAnswer) error {
	mark := func(answered bool) (string, bool) {
		r.mu.Lock()
		defer r.mu.Unlock()
		at := slices.IndexFunc(r.questions, func(open Question) bool { return open.ID == id })
		if at < 0 || answered && r.questions[at].answered {
			return "", false
		}
		r.questions[at].answered = answered
		return r.questions[at].asked, true
	}
	asked, open := mark(true)
	if !open {
		return ErrQuestionGone
	}
	err := r.Agent.Answer(ctx, asked, answer)
	if errors.Is(err, ErrAnswerUnfit) {
		mark(false)
	}
	return err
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
