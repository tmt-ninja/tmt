//go:build darwin || linux

package headless

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

const (
	callBudget     = 40 * time.Second
	streamMaximum  = 32 << 20
	connectTimeout = 2 * time.Second
)

// ErrNoRunner: nothing listens for this member, so nothing was sent.
var ErrNoRunner = errors.New("the headless agent does not answer")

// Refusal is what a runner did not do, and why.
type Refusal struct{ Kind, Reason string }

func (e *Refusal) Error() string { return e.Reason }

// Send gives a member's agent a message.
func Send(ctx context.Context, root home.Root, pane string, message Message) (Outcome, error) {
	answer, err := ask(ctx, root, pane, request{Do: "send", Message: &message})
	switch {
	case errors.Is(err, ErrNoRunner):
		return OutcomeRefused, err
	case err != nil:
		return OutcomeUncertain, err
	case answer.Outcome != OutcomeAccepted:
		return answer.Outcome, errors.New(answer.Reason)
	}
	return answer.Outcome, nil
}

// Interrupt ends the running turn.
func Interrupt(ctx context.Context, root home.Root, pane string) error {
	_, err := ask(ctx, root, pane, request{Do: "interrupt"})
	return err
}

// Answer resolves one open question, once.
func Answer(ctx context.Context, root home.Root, pane, question string, answer core.FormAnswer) error {
	_, err := ask(ctx, root, pane, request{Do: "answer", Question: question, Answer: &answer})
	return err
}

// ReadStream returns what happened after a cursor. With wait it returns as
// soon as something does.
func ReadStream(ctx context.Context, root home.Root, pane string, after uint64, wait time.Duration) (*Stream, error) {
	answer, err := ask(ctx, root, pane, request{Do: "stream", After: after, WaitMs: uint64(wait.Milliseconds())})
	if err == nil && answer.Stream == nil {
		err = errNoReply
	}
	return answer.Stream, err
}

// Questions reads only what is open now.
func Questions(ctx context.Context, root home.Root, pane string) ([]Question, error) {
	answer, err := ask(ctx, root, pane, request{Do: "questions"})
	if err != nil || answer.Stream == nil {
		return nil, cmp.Or(err, errNoReply)
	}
	return answer.Stream.Questions, nil
}

func ask(ctx context.Context, root home.Root, pane string, asked request) (response, error) {
	ctx, cancel := context.WithTimeout(ctx, callBudget)
	defer cancel()
	socket, err := (&net.Dialer{Timeout: connectTimeout}).DialContext(ctx, "unix", SocketPath(root, pane))
	if err != nil {
		return response{}, fmt.Errorf("%w: %w", ErrNoRunner, err)
	}
	defer socket.Close()
	stop := context.AfterFunc(ctx, func() { _ = socket.Close() })
	defer stop()
	body, err := output.Marshal(asked)
	if err != nil {
		return response{}, err
	}
	if _, err := socket.Write(append(body, '\n')); err != nil {
		return response{}, errNoReply
	}
	line, err := bufio.NewReader(io.LimitReader(socket, streamMaximum)).ReadBytes('\n')
	if err != nil {
		return response{}, errNoReply
	}
	var answer response
	if err := json.Unmarshal(line, &answer); err != nil {
		return response{}, errNoReply
	}
	if answer.Refused != "" {
		return answer, &Refusal{Kind: answer.Refused, Reason: answer.Reason}
	}
	return answer, nil
}
