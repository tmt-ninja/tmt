package invoke

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// lifelineGrace is how long a lifeline child gets to finish after its input
// closes (line_channel.rs LIFELINE_GRACE).
const lifelineGrace = 2 * time.Second

// ExchangeFrames sends one request and accepts frames until frame reports
// the final one (exchange_lifeline_frames). Stop closes the child's input,
// and the exchange then succeeds only if the final frame arrives and the
// child exits cleanly with nothing more within the lifeline grace; the
// channel is closed after such a drain. A failed exchange asks the owned
// group to stop, gives it the grace, then reaps it.
func (l *LineChannel) ExchangeFrames(payload []byte, deadline time.Time, stop func() bool, frame func([]byte) (bool, error)) ([]byte, *Error) {
	stopped := func() bool { return stop != nil && stop() }
	if _, err := budget(deadline, stopped()); err != nil {
		return nil, err
	}
	if len(l.pending) != 0 {
		return nil, ioFailure(errors.New("read pending stream frames before sending a request"))
	}
	if len(payload) > l.limit || bytes.IndexByte(payload, '\n') >= 0 {
		return nil, ioFailure(errors.New("one bounded newline-free frame is required"))
	}
	if l.child == nil {
		return nil, ioFailure(errors.New("channel is closed"))
	}
	var drain *time.Time
	result, err := l.frames(payload, deadline, stopped, frame, &drain)
	if err != nil {
		c := l.child
		l.child = nil
		c.terminateWithin(lifelineGrace)
		err.Cleanup, err.CleanupErr = c.cleanup()
		return nil, err
	}
	if drain != nil {
		output, closeErr := l.Close(*drain, nil)
		if closeErr != nil {
			return nil, closeErr
		}
		if !output.Status.Success() || len(output.Stdout) != 0 {
			return nil, ioFailure(errors.New("lifeline child did not finish with one response and a clean exit"))
		}
	}
	return result, nil
}

// ExchangeDrain is ExchangeFrames for a single response frame
// (exchange_lifeline_drain).
func (l *LineChannel) ExchangeDrain(payload []byte, deadline time.Time, stop func() bool) ([]byte, *Error) {
	return l.ExchangeFrames(payload, deadline, stop, func([]byte) (bool, error) { return true, nil })
}

func (l *LineChannel) frames(payload []byte, deadline time.Time, stopped func() bool, frame func([]byte) (bool, error), drain **time.Time) ([]byte, *Error) {
	c := l.child
	input := append(append([]byte{}, payload...), '\n')
	written := 0
	var output []byte
	buffer := make([]byte, readChunk)
	for {
		stop := stopped()
		if *drain == nil && stop && written == len(input) {
			until := time.Now().Add(lifelineGrace)
			*drain = &until
			_ = c.stdin.Close()
			c.stdin = nil
		}
		var err *Error
		if *drain != nil {
			_, err = budget(**drain, false)
		} else {
			_, err = budget(deadline, stop)
		}
		if err != nil {
			return nil, err
		}
		if err := l.readStderr(buffer); err != nil {
			return nil, err
		}
		if written < len(input) {
			_ = c.stdin.SetWriteDeadline(time.Now().Add(slice))
			n, writeErr := c.stdin.Write(input[written:])
			written += n
			if writeErr != nil && !errors.Is(writeErr, os.ErrDeadlineExceeded) {
				return nil, ioFailure(writeErr)
			}
		}
		_ = c.stdout.SetReadDeadline(time.Now().Add(slice))
		n, readErr := c.stdout.Read(buffer)
		chunk := buffer[:n]
		for len(chunk) > 0 {
			newline := bytes.IndexByte(chunk, '\n')
			body := chunk
			if newline >= 0 {
				body = chunk[:newline]
			}
			if len(body) > l.limit-len(output) {
				return nil, &Error{Kind: FailureOutputLimit, Stream: Stdout}
			}
			output = append(output, body...)
			if newline < 0 {
				break
			}
			chunk = chunk[newline+1:]
			if written != len(input) {
				return nil, ioFailure(errUnexpectedResponse)
			}
			final, frameErr := frame(output)
			if frameErr != nil {
				return nil, ioFailure(frameErr)
			}
			if final {
				if len(chunk) > 0 {
					return nil, ioFailure(errUnexpectedResponse)
				}
				return output, nil
			}
			output = nil
		}
		switch {
		case readErr == io.EOF:
			return nil, ioFailure(io.ErrUnexpectedEOF)
		case readErr != nil && !errors.Is(readErr, os.ErrDeadlineExceeded):
			return nil, ioFailure(readErr)
		}
	}
}

// terminateWithin asks an owned group to stop and waits up to grace for it.
func (c *child) terminateWithin(grace time.Duration) {
	if c.reaped || c.group != NewGroup {
		return
	}
	if sys.TerminateChildGroup(c.cmd.Process.Pid) != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	if _, _, err := sys.WaitChildResult(ctx, c.cmd.Process); err == nil {
		c.reaped = true
	}
}
