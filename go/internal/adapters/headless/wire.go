//go:build darwin || linux

package headless

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/tmt-ninja/tmt/go/internal/output"
)

// wireLineLimit bounds one line of an agent: a whole diff fits.
const wireLineLimit = 32 << 20

var errAgentEnded = errors.New("the agent has ended")

// wire is JSON-RPC in lines over an agent's own pipes.
type wire struct {
	out     io.Writer
	writeMu sync.Mutex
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
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *wireError) Error() string { return e.Message }

func newWire(out io.Writer) *wire {
	return &wire{out: out, waiting: make(map[uint64]chan wireMessage), ended: make(chan struct{})}
}

// read delivers replies to their callers, and all else to handle, in order,
// until the agent closes its output.
func (w *wire) read(in io.Reader, handle func(wireMessage)) {
	defer close(w.ended)
	lines := bufio.NewScanner(in)
	lines.Buffer(make([]byte, 64<<10), wireLineLimit)
	for lines.Scan() {
		var message wireMessage
		if json.Unmarshal(lines.Bytes(), &message) != nil {
			continue
		}
		if message.Method != "" {
			handle(message)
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
}

func (w *wire) send(value any) error {
	line, err := output.Marshal(value)
	if err != nil {
		return err
	}
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	_, err = w.out.Write(append(line, '\n'))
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
	if err := w.send(struct {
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
