//go:build darwin || linux

package headless

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	codexCallBudget = 30 * time.Second
	codexStopGrace  = 5 * time.Second
	eventQueue      = 1024
)

// NotTrustedError: Codex has no trust on record for the folder. To start there
// anyway would make Codex record it, which is the person's decision.
type NotTrustedError struct{ Folder string }

func (e *NotTrustedError) Error() string {
	return "Codex has not been told to trust the folder " + e.Folder
}

// Codex drives one `codex app-server` over its own pipes.
type Codex struct {
	installed os.FileInfo
	nextCheck time.Time
	child     *exec.Cmd
	self      runtime.Incarnation
	wire      *wire
	out       io.Closer
	events    chan Event
	done      chan struct{}
	// stopping is closed when nobody has to take events any more.
	stopping chan struct{}
	stop     sync.Once

	sending sync.Mutex // one message after the other, so each sees the turn of the last
	// answering is held from the last look at a question until its answer is
	// out, and by whatever takes a question away: Codex may use its ID again.
	answering sync.Mutex
	// producers are those that emit beside the reader, which closes events.
	producers sync.WaitGroup

	mu        sync.Mutex
	closing   bool   // no producer may begin any more
	ended     string // the last turn that ended
	thread    string
	turn      string
	effort    string
	asked     uint64 // counts the questions, for Codex uses its own IDs again
	questions map[string]*codexQuestion
	reviewer  string
	// changes are those of running work, as far as they can be shown whole.
	changes map[string][]core.FormFileChange
}

type codexQuestion struct {
	request json.RawMessage
	form    core.ProviderForm
	bytes   int
	// claimed: an answer is on its way or went out, so no other one may.
	claimed bool
	// sent is the answer that went out. The question stays until Codex says
	// that it is over, or its turn is.
	sent *Given
	// reply turns a fitting answer into Codex's own result.
	reply func(core.FormAnswer) (any, error)
}

// StartCodex starts the app-server that server describes. Its arguments and
// environment are the member's own; only the pipes are added here.
func StartCodex(ctx context.Context, observer runtime.Observer, server ports.ProcessSpec, stderr *os.File) (*Codex, error) {
	child := exec.Command(server.Path, server.Args...)
	child.Dir, child.Env, child.Stderr = server.Dir, server.Env, stderr
	pipe, err := child.StdinPipe()
	if err != nil {
		return nil, err
	}
	in, ok := pipe.(agentInput)
	if !ok {
		return nil, errors.New("this system has no pipe with a time limit")
	}
	out, err := child.StdoutPipe()
	if err != nil {
		return nil, err
	}
	installed, _ := os.Stat(child.Path)
	if err := child.Start(); err != nil {
		return nil, err
	}
	// Until Wait below nobody else can have its number.
	seen, _ := observer.ObserveOwnedChild(ctx, child.Process)
	agent := &Codex{installed: installed, child: child, self: seen.Incarnation, wire: newWire(in), out: out, events: make(chan Event, eventQueue),
		done: make(chan struct{}), stopping: make(chan struct{}),
		questions: make(map[string]*codexQuestion), changes: make(map[string][]core.FormFileChange)}
	go func() {
		lost := agent.wire.read(out, agent.handle)
		if lost != nil {
			_ = child.Process.Kill() // It would go on, and nobody would know how.
		}
		ended := child.Wait()
		select {
		case <-agent.stopping:
		default:
			if why := cmp.Or(lost, ended); why != nil {
				agent.emit(Event{Kind: EventNotice, Text: "Codex ended: " + why.Error()})
			}
		}
		agent.mu.Lock()
		agent.closing = true
		agent.mu.Unlock()
		agent.producers.Wait()
		close(agent.events)
		close(agent.done)
	}()
	ctx, cancel := context.WithTimeout(ctx, codexCallBudget)
	defer cancel()
	var hello struct {
		UserAgent string `json:"userAgent"`
	}
	err = agent.wire.call(ctx, "initialize", map[string]any{
		"clientInfo":   map[string]string{"name": "tmt", "title": "TMT", "version": "1"},
		"capabilities": map[string]bool{"experimentalApi": true},
	}, &hello)
	if err == nil {
		err = agent.wire.send(ctx, map[string]string{"method": "initialized"})
	}
	if err != nil {
		agent.Stop()
		return nil, fmt.Errorf("Codex did not answer: %w", err)
	}
	if err := knowsHeadless(hello.UserAgent); err != nil {
		agent.Stop()
		return nil, err
	}
	return agent, nil
}

// The first version whose protocol this adapter was tried with.
var codexMinimum = [3]int{0, 180, 0}

// knowsHeadless reads "<client>/<version> (<system>…".
func knowsHeadless(userAgent string) error {
	_, version, _ := strings.Cut(userAgent, "/")
	version, _, _ = strings.Cut(version, " ")
	number, _, _ := strings.Cut(version, "-")
	var parts [3]int
	if read, _ := fmt.Sscanf(number, "%d.%d.%d", &parts[0], &parts[1], &parts[2]); read != len(parts) {
		return errors.New("Codex did not say its version")
	}
	if slices.Compare(parts[:], codexMinimum[:]) < 0 {
		return fmt.Errorf("Codex %s is too old to run headless; update it to %d.%d.%d or newer", version, codexMinimum[0], codexMinimum[1], codexMinimum[2])
	}
	return nil
}

func (c *Codex) Process() runtime.Incarnation { return c.self }
func (c *Codex) Events() <-chan Event         { return c.events }

// produce lets a goroutine beside the reader emit until it calls
// producers.Done. It is false once the agent has ended.
func (c *Codex) produce() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.closing {
		c.producers.Add(1)
	}
	return !c.closing
}

type codexSettings struct {
	reviewer string
	Sandbox  string          `json:"sandbox_mode"`
	Approval json.RawMessage `json:"approval_policy"`
	codexProjects
}

type codexProjects struct {
	Projects map[string]struct {
		Trust string `json:"trust_level"`
	} `json:"projects"`
}

// trustLayers are the places that a person or their administrator writes. A
// flag of this start and a file of the project itself prove no trust.
var trustLayers = []string{"user", "system", "mdm", "enterpriseManaged"}

// settings reads what Codex has on record for a folder, and writes nothing.
// Trust counts only when it is on record and nothing contradicts it.
func (c *Codex) settings(ctx context.Context, folder, own string) (codexSettings, error) {
	var read struct {
		Config codexSettings `json:"config"`
		Layers []struct {
			Name struct {
				Type string `json:"type"`
			} `json:"name"`
			Config struct {
				codexProjects
				Reviewer json.RawMessage `json:"approvals_reviewer"`
			} `json:"config"`
			Disabled *string `json:"disabledReason"`
		} `json:"layers"`
	}
	if err := c.wire.call(ctx, "config/read", map[string]any{"cwd": folder, "includeLayers": true}, &read); err != nil {
		return codexSettings{}, fmt.Errorf("could not read Codex's settings: %w", err)
	}
	if len(read.Layers) == 0 {
		return codexSettings{}, errors.New("Codex did not say where its settings come from")
	}
	trusted, places := false, trustPlaces(folder)
	look := func(projects codexProjects, recorded bool) {
		for _, place := range places {
			switch level := projects.Projects[place].Trust; {
			case level == "trusted":
				trusted = trusted || recorded
			case level != "":
				places = nil // Said otherwise somewhere: the person decides.
			}
		}
	}
	look(read.Config.codexProjects, false)
	if own != "" && !core.ValidCodexReviewer(own) {
		return codexSettings{}, errors.New("unknown approval reviewer")
	}
	read.Config.reviewer = own
	for _, layer := range read.Layers {
		if layer.Disabled == nil {
			trustedSource := slices.Contains(trustLayers, layer.Name.Type)
			look(layer.Config.codexProjects, trustedSource)
			// Codex returns layers in descending precedence. Ignore the merged
			// value, which includes project files and session flags.
			if trustedSource && read.Config.reviewer == "" && len(layer.Config.Reviewer) > 0 {
				var value string
				if json.Unmarshal(layer.Config.Reviewer, &value) != nil || !core.ValidCodexReviewer(value) {
					return codexSettings{}, errors.New("Codex reported an unknown approval reviewer")
				}
				read.Config.reviewer = value
			}
		}
	}
	if !trusted || places == nil {
		return codexSettings{}, &NotTrustedError{Folder: folder}
	}
	read.Config.reviewer = cmp.Or(read.Config.reviewer, "user")
	return read.Config, nil
}

// CheckCodex says why Codex could not start headless in a folder. It opens no
// conversation, so nothing is recorded.
func CheckCodex(ctx context.Context, observer runtime.Observer, server ports.ProcessSpec, own string) (string, error) {
	agent, err := StartCodex(ctx, observer, server, nil)
	if err != nil {
		return "", err
	}
	defer agent.Stop()
	ctx, cancel := context.WithTimeout(ctx, codexCallBudget)
	defer cancel()
	settings, err := agent.settings(ctx, server.Dir, own)
	if err != nil {
		return "", err
	}
	return settings.reviewer, nil
}

// Reviewer is the reviewer Codex confirmed for the open thread.
func (c *Codex) Reviewer() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reviewer
}

// Open names the folder, the sandbox, the approval policy and who approves in
// every start. What the member's options leave out is read from Codex first.
func (c *Codex) Open(ctx context.Context, start Start) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, codexCallBudget)
	defer cancel()
	settings, err := c.settings(ctx, start.Folder, start.Reviewer)
	if err != nil {
		return "", err
	}
	reviewer := settings.reviewer
	params := map[string]any{"cwd": start.Folder, "approvalsReviewer": reviewer}
	params["sandbox"] = cmp.Or(start.Sandbox, settings.Sandbox, "workspace-write")
	switch {
	case start.Approval != "":
		params["approvalPolicy"] = start.Approval
	case len(settings.Approval) != 0 && string(settings.Approval) != "null":
		params["approvalPolicy"] = settings.Approval
	default:
		params["approvalPolicy"] = "on-request"
	}
	if start.Model != "" {
		params["model"] = start.Model
	}
	method := "thread/start"
	if start.Conversation != "" {
		method = "thread/resume"
		params["threadId"], params["excludeTurns"] = start.Conversation, true
	}
	var opened struct {
		Reviewer string `json:"approvalsReviewer"`
		Thread   struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if err := c.wire.call(ctx, method, params, &opened); err != nil {
		return "", err
	}
	if opened.Thread.ID == "" || start.Conversation != "" && opened.Thread.ID != start.Conversation {
		return "", errors.New("Codex opened another conversation")
	}
	// Older Codex versions call auto_review guardian_subagent.
	if !core.ValidCodexReviewer(opened.Reviewer) || (reviewer == "user") != (opened.Reviewer == "user") {
		return "", errors.New("Codex did not confirm the requested approval reviewer")
	}
	c.mu.Lock()
	c.thread, c.effort = opened.Thread.ID, start.Effort
	c.reviewer = opened.Reviewer
	c.mu.Unlock()
	return opened.Thread.ID, nil
}

func (c *Codex) Send(ctx context.Context, message Message) (Outcome, error) {
	c.sending.Lock()
	defer c.sending.Unlock()
	ctx, cancel := context.WithTimeout(ctx, codexCallBudget)
	defer cancel()
	outcome, err := c.sendOnce(ctx, message)
	var refused *wireError
	if errors.As(err, &refused) && refused.Code == codexTurnMoved {
		// The turn ended in between or takes no more input, and Codex took
		// nothing: the message begins the next turn, or waits for it.
		message.After = true
		outcome, err = c.sendOnce(ctx, message)
	}
	return outcome, err
}

// codexTurnMoved marks a refused steer. Codex has no code of its own for it.
const codexTurnMoved = 1

func (c *Codex) sendOnce(ctx context.Context, message Message) (Outcome, error) {
	c.mu.Lock()
	thread, turn, effort := c.thread, c.turn, c.effort
	c.mu.Unlock()
	params := map[string]any{"threadId": thread, "clientUserMessageId": message.ID,
		"input": []any{map[string]any{"type": "text", "text": message.Text}}}
	method := "turn/start"
	switch {
	case turn != "" && message.After:
		method = "thread/queue/add"
	case turn != "":
		method = "turn/steer"
		params["expectedTurnId"] = turn
	case effort != "":
		params["effort"] = effort
	}
	var began struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	err := c.wire.call(ctx, method, params, &began)
	var refused *wireError
	switch {
	case err == nil:
		if method == "turn/start" && began.Turn.ID != "" {
			c.mu.Lock()
			if c.turn == "" && c.ended != began.Turn.ID {
				c.turn = began.Turn.ID
			}
			c.mu.Unlock()
		}
		return OutcomeAccepted, nil
	case method == "turn/steer" && errors.As(err, &refused):
		return OutcomeRefused, &wireError{Code: codexTurnMoved, Message: refused.Message}
	case errors.As(err, &refused), errors.Is(err, errAgentEnded):
		return OutcomeRefused, err
	default:
		return OutcomeUncertain, err
	}
}

func (c *Codex) Interrupt(ctx context.Context) error {
	c.mu.Lock()
	thread, turn := c.thread, c.turn
	c.mu.Unlock()
	if turn == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, codexCallBudget)
	defer cancel()
	return c.wire.call(ctx, "turn/interrupt", map[string]string{"threadId": thread, "turnId": turn}, nil)
}

// Answer claims the question before the answer goes out, so a second answer
// finds none. The question itself is over when Codex says so.
func (c *Codex) Answer(ctx context.Context, id string, answer core.FormAnswer) error {
	if !c.produce() {
		return ErrQuestionGone
	}
	defer c.producers.Done()
	turn, err := c.deliver(ctx, id, answer)
	if err == nil && answer.Reason != nil && strings.TrimSpace(*answer.Reason) != "" {
		c.tellReason(ctx, turn, *answer.Reason)
	}
	return err
}

// deliver sends an answer while its question cannot go away, and says which
// turn had asked.
func (c *Codex) deliver(ctx context.Context, id string, answer core.FormAnswer) (string, error) {
	c.answering.Lock()
	defer c.answering.Unlock()
	c.mu.Lock()
	question, turn := c.questions[id], c.turn
	c.mu.Unlock()
	if question == nil || question.claimed {
		return "", ErrQuestionGone
	}
	result, err := question.reply(answer)
	if err != nil {
		return "", err
	}
	question.claimed = true
	if err := c.wire.send(ctx, map[string]any{"id": question.request, "result": result}); err != nil {
		return "", errors.Join(errNoReply, err)
	}
	question.sent = given(answer)
	return turn, nil
}

// tellReason: Codex has no place for a reason in its answer, so it is said in
// the turn that asked, and never in another one.
func (c *Codex) tellReason(ctx context.Context, turn, reason string) {
	c.mu.Lock()
	thread := c.thread
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, codexCallBudget)
	defer cancel()
	err := errors.New("its turn is not known")
	if turn != "" {
		err = c.wire.call(ctx, "turn/steer", map[string]any{"threadId": thread, "expectedTurnId": turn,
			"input": []any{map[string]any{"type": "text", "text": reason}}}, nil)
	}
	if err != nil {
		c.emit(Event{Kind: EventNotice, Text: "Codex got the refusal, but perhaps not its reason: " + err.Error()})
	}
}

// Stop closes Codex's input, which ends it, and presses on when it stays. It
// returns within a few seconds, whatever Codex does.
func (c *Codex) Stop() {
	c.stop.Do(func() { close(c.stopping) })
	_ = c.wire.out.Close()
	for _, press := range []func() error{
		func() error { return sys.TerminateProcess(c.child.Process) },
		c.child.Process.Kill,
		c.out.Close, // Another process may hold the pipe open.
	} {
		select {
		case <-c.done:
			return
		case <-time.After(codexStopGrace):
			_ = press()
		}
	}
	<-c.done
}

func (c *Codex) emit(event Event) {
	event.AtMs = uint64(time.Now().UnixMilli())
	select {
	case c.events <- event:
		return
	default:
	}
	select {
	case c.events <- event:
	case <-c.stopping:
	}
}

type codexItem struct {
	Phase   string          `json:"phase"`
	ID      string          `json:"id"`
	Type    string          `json:"type"`
	Text    string          `json:"text"`
	Command string          `json:"command"`
	Status  string          `json:"status"`
	Output  *string         `json:"aggregatedOutput"`
	Exit    *int            `json:"exitCode"`
	Tool    string          `json:"tool"`
	Server  string          `json:"server"`
	Query   string          `json:"query"`
	Args    json.RawMessage `json:"arguments"`
	Changes []struct {
		Path string `json:"path"`
		Kind struct {
			Type string `json:"type"`
			To   string `json:"move_path"`
		} `json:"kind"`
		Diff *string `json:"diff"`
	} `json:"changes"`
	Content []struct {
		Text string `json:"text"`
	} `json:"content"`
}

// codexNotes are the notifications that are read here. All others may change
// their shape as they like.
var codexNotes = []string{"turn/started", "turn/completed", "item/agentMessage/delta", "item/started", "item/completed", "serverRequest/resolved", "error"}

func (c *Codex) handle(message wireMessage) error {
	if len(message.ID) != 0 {
		c.ask(message)
		return nil
	}
	if !slices.Contains(codexNotes, message.Method) {
		switch message.Method {
		case "item/autoApprovalReview/started", "item/autoApprovalReview/completed", "autoApprovalReview/strictReviewRequired":
			c.reviewStatus(message)
		case "thread/status/changed":
			c.threadStatus(message)
		case "mcpServer/startupStatus/updated", "mcpServer/oauthLogin/completed",
			"account/updated", "account/login/completed", "account/rateLimits/updated",
			"modelProvider/authRecoveryStarted", "modelProvider/authRecoveryCompleted",
			"warning", "guardianWarning", "configWarning", "deprecationNotice":
			c.status(message)
		}
		return nil
	}
	var note struct {
		Thread    string          `json:"threadId"`
		TurnID    string          `json:"turnId"`
		ItemID    string          `json:"itemId"`
		Delta     string          `json:"delta"`
		RequestID json.RawMessage `json:"requestId"`
		WillRetry bool            `json:"willRetry"`
		Item      codexItem       `json:"item"`
		Turn      struct {
			ID     string     `json:"id"`
			Status string     `json:"status"`
			Error  *wireError `json:"error"`
		} `json:"turn"`
		Error *wireError `json:"error"`
	}
	if err := json.Unmarshal(message.Params, &note); err != nil {
		return fmt.Errorf("its %s cannot be read: %w", message.Method, err)
	}
	if c.ofHelper(note.Thread) {
		return nil
	}
	switch message.Method {
	case "turn/started":
		if note.Turn.ID == "" {
			c.emit(Event{Kind: EventNotice, Text: "Codex began a turn without saying which. TMT cannot follow that turn."})
			return nil
		}
		c.mu.Lock()
		c.turn = note.Turn.ID
		c.mu.Unlock()
		c.emit(Event{Kind: EventTurnStarted, ID: note.Turn.ID})
	case "turn/completed":
		c.answering.Lock()
		c.mu.Lock()
		if note.Turn.ID == "" || note.Turn.ID == c.ended || c.turn != "" && c.turn != note.Turn.ID {
			c.mu.Unlock()
			c.answering.Unlock()
			if note.Turn.ID == "" {
				c.emit(Event{Kind: EventNotice, Text: "Codex ended a turn without saying which, so nothing changed here. If it seems to work on, interrupt it."})
			}
			return nil
		}
		c.ended, c.turn = note.Turn.ID, ""
		// One conversation has one turn at a time, and only a turn asks.
		gone := make([]Event, 0, len(c.questions))
		for _, id := range slices.Sorted(maps.Keys(c.questions)) {
			gone = append(gone, Event{Kind: EventQuestionGone, ID: id, Answer: c.questions[id].sent})
		}
		clear(c.questions)
		clear(c.changes)
		c.mu.Unlock()
		c.answering.Unlock()
		for _, event := range gone {
			c.emit(event)
		}
		ended := Event{Kind: EventTurnEnded, ID: note.Turn.ID, State: "done"}
		switch note.Turn.Status {
		case "completed":
		case "interrupted":
			ended.State = "interrupted"
		default:
			ended.State = "failed"
			if note.Turn.Error != nil {
				ended.cause, ended.Text = note.Turn.Error.explain(false)
			}
		}
		c.emit(ended)
	case "item/agentMessage/delta":
		c.emit(Event{Kind: EventTextPart, ID: note.ItemID, Text: note.Delta})
	case "item/started", "item/completed":
		c.item(note.TurnID, note.Item, message.Method == "item/completed")
	case "serverRequest/resolved":
		c.resolved(note.RequestID)
	case "error":
		if note.Error != nil {
			kind, line := note.Error.explain(note.WillRetry)
			c.emit(Event{Kind: EventNotice, cause: kind, Text: line})
		}
	}
	return nil
}

// ofHelper: the agent's helpers have conversations of their own, which are not
// the member's.
func (c *Codex) ofHelper(thread string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return thread != "" && c.thread != "" && thread != c.thread
}

// asking is the open question of one request of Codex. The caller holds mu.
func (c *Codex) asking(request json.RawMessage) (string, *codexQuestion) {
	for id, question := range c.questions {
		if bytes.Equal(question.request, request) {
			return id, question
		}
	}
	return "", nil
}

// resolved reports whether it closed an open question under this request ID.
func (c *Codex) resolved(request json.RawMessage) bool {
	c.answering.Lock()
	c.mu.Lock()
	id, question := c.asking(request)
	delete(c.questions, id)
	c.mu.Unlock()
	c.answering.Unlock()
	if question != nil {
		c.emit(Event{Kind: EventQuestionGone, ID: id, Answer: question.sent})
	}
	return question != nil
}

func (c *Codex) item(turn string, item codexItem, whole bool) {
	event := Event{Kind: EventWork, ID: item.ID, State: "running"}
	if whole {
		event.State = "done"
		switch item.Status {
		case "failed":
			event.State = "failed"
		case "declined":
			event.State = "refused"
		}
	}
	switch item.Type {
	case "userMessage":
		if whole {
			var said []string
			for _, part := range item.Content {
				said = append(said, part.Text)
			}
			c.emit(Event{Kind: EventMessage, turn: turn, ID: item.ID, Text: strings.Join(said, "\n")})
		}
		return
	case "agentMessage":
		if whole {
			c.emit(Event{Kind: EventText, turn: turn, phase: item.Phase, ID: item.ID, Text: item.Text})
		}
		return
	case "commandExecution":
		event.Work = &Work{Kind: "command", Title: item.Command, Command: item.Command, Exit: item.Exit}
		if item.Output != nil {
			event.Work.Output = *item.Output
		}
	case "fileChange":
		files := make([]core.FormFileChange, 0, len(item.Changes))
		var names []string
		size, shown := 0, true
		for _, change := range item.Changes {
			file := core.FormFileChange{Path: change.Path, Change: change.Kind.Type, To: change.Kind.To}
			if change.Diff != nil {
				file.Diff = *change.Diff
			}
			size += len(file.Path) + len(file.To) + len(file.Diff)
			shown = shown && file.Path != "" && file.Change != "" && change.Diff != nil
			files = append(files, file)
			names = append(names, cmp.Or(file.To, file.Path))
		}
		c.mu.Lock()
		if whole {
			delete(c.changes, item.ID) // Only running work asks.
		} else if shown && size <= questionBytes {
			c.changes[item.ID] = files
		}
		c.mu.Unlock()
		event.Work = &Work{Kind: "files", Title: strings.Join(names, ", "), Files: files}
	case "mcpToolCall":
		event.Work = &Work{Kind: "tool", Title: item.Server + "." + item.Tool, Command: string(item.Args)}
	case "webSearch":
		event.Work = &Work{Kind: "tool", Title: "web search", Command: item.Query}
	case "plan":
		if !whole {
			return
		}
		event.Work = &Work{Kind: "plan", Title: "Plan", Output: item.Text}
	default:
		return // Thinking and bookkeeping of the provider.
	}
	c.emit(event)
}
