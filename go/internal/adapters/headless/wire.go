//go:build darwin || linux

package headless

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/output"
)

const (
	// wireLineLimit bounds one line of an agent: a whole diff fits.
	wireLineLimit = 32 << 20
	// wireWriteLimit is how long an agent may leave its input unread.
	wireWriteLimit = 10 * time.Second
)

var errAgentEnded = errors.New("the agent has ended")

// agentInput is the write end of an agent's pipe.
type agentInput interface {
	io.WriteCloser
	SetWriteDeadline(limit time.Time) error
}

// wire is JSON-RPC in lines over an agent's own pipes.
type wire struct {
	out     agentInput
	writing chan struct{} // holds one token while a line goes out
	mu      sync.Mutex
	next    uint64
	waiting map[uint64]chan wireMessage
	ended   chan struct{}
}

type wireMessage struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *wireError      `json:"error,omitempty"`
}

type wireError struct {
	Info    json.RawMessage `json:"codexErrorInfo,omitempty"`
	Code    int             `json:"code"`
	Message string          `json:"message"`
}

func (e *wireError) Error() string { return e.Message }

func newWire(out agentInput) *wire {
	return &wire{out: out, writing: make(chan struct{}, 1), waiting: make(map[uint64]chan wireMessage), ended: make(chan struct{})}
}

// read delivers replies to their callers, and all else to handle, in order,
// until the agent closes its output. An error means that something it said is
// lost, after which nothing here may be relied on.
func (w *wire) read(in io.Reader, handle func(wireMessage) error) error {
	defer close(w.ended)
	lines := bufio.NewScanner(in)
	lines.Buffer(make([]byte, 64<<10), wireLineLimit)
	for lines.Scan() {
		line := bytes.TrimSpace(lines.Bytes())
		if len(line) == 0 || line[0] != '{' {
			continue // No message: a library's own word.
		}
		var message wireMessage
		if err := json.Unmarshal(line, &message); err != nil {
			return fmt.Errorf("it sent a broken message: %w", err)
		}
		if message.Method != "" {
			if err := handle(message); err != nil {
				return err
			}
			continue
		}
		var id uint64
		if json.Unmarshal(message.ID, &id) != nil {
			continue
		}
		w.mu.Lock()
		reply := w.waiting[id]
		delete(w.waiting, id)
		w.mu.Unlock()
		if reply != nil {
			reply <- message
		}
	}
	return lines.Err()
}

// send never waits longer than wireWriteLimit or ctx. A line that went out in
// part cannot be mended, so it ends the agent.
func (w *wire) send(ctx context.Context, value any) error {
	line, err := output.Marshal(value)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, wireWriteLimit)
	defer cancel()
	select {
	case w.writing <- struct{}{}:
	case <-ctx.Done():
		return errors.New("the agent does not read what it is sent")
	}
	defer func() { <-w.writing }()
	limit, _ := ctx.Deadline()
	if err := w.out.SetWriteDeadline(limit); err != nil {
		return err
	}
	written, err := w.out.Write(append(line, '\n'))
	if err != nil && written > 0 {
		_ = w.out.Close()
	}
	return err
}

// errNoReply is a request that went out and got no answer: what it did is
// not known.
var errNoReply = errors.New("the agent did not answer")

func (w *wire) call(ctx context.Context, method string, params, result any) error {
	reply := make(chan wireMessage, 1)
	w.mu.Lock()
	w.next++
	id := w.next
	w.waiting[id] = reply
	w.mu.Unlock()
	drop := func() {
		w.mu.Lock()
		delete(w.waiting, id)
		w.mu.Unlock()
	}
	select {
	case <-w.ended:
		drop()
		return errAgentEnded
	default:
	}
	if err := w.send(ctx, struct {
		ID     uint64 `json:"id"`
		Method string `json:"method"`
		Params any    `json:"params"`
	}{id, method, params}); err != nil {
		drop()
		return errors.Join(errNoReply, err)
	}
	var message wireMessage
	select {
	case message = <-reply:
	case <-ctx.Done():
		drop()
		return fmt.Errorf("%w: %s", errNoReply, method)
	case <-w.ended:
		select {
		case message = <-reply:
		default:
			return errNoReply
		}
	}
	if message.Error != nil {
		return message.Error
	}
	if result == nil {
		return nil
	}
	return json.Unmarshal(message.Result, result)
}
