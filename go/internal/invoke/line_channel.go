package invoke

import (
	"bytes"
	"errors"
	"io"
	"os"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// LineChannel is one child that answers newline-framed requests on stdout,
// a port of tmt-invoke line_channel.rs (ordinary exchange, streaming
// receive, close and terminate; the lifeline exchange modes come with the
// Ops board). A failed exchange closes and reaps the child; nothing replays.
type LineChannel struct {
	child       *child
	pending     []byte
	stderrBytes []byte
	limit       int
}

// LineChannelOptions start a line channel.
type LineChannelOptions struct {
	Program  string
	Args     []string
	Deadline time.Time
	// MaxFrameBytes bounds each response frame and the cumulative stderr.
	MaxFrameBytes int
	Launch        LaunchOptions
}

const readChunk = 8192

func ioFailure(cause error) *Error {
	return &Error{Kind: FailureIO, Phase: PhaseCommunicate, Cause: cause}
}

var errUnexpectedResponse = errors.New("unexpected output outside the response frame")

// StartLineChannel starts the child with its stdin kept open.
func StartLineChannel(options LineChannelOptions, stop func() bool) (*LineChannel, *Error) {
	stopped := func() bool { return stop != nil && stop() }
	if _, err := budget(options.Deadline, stopped()); err != nil {
		return nil, err
	}
	c, err := startChild(options.Program, options.Args, options.Launch)
	if err != nil {
		return nil, err
	}
	return &LineChannel{child: c, limit: options.MaxFrameBytes}, nil
}

// Pid is the child's process id while the channel is open.
func (l *LineChannel) Pid() (int, bool) {
	if l.child == nil {
		return 0, false
	}
	return l.child.cmd.Process.Pid, true
}

// Stderr is what the child wrote to stderr so far.
func (l *LineChannel) Stderr() []byte { return l.stderrBytes }

// Exchange sends one newline-free frame and returns one response frame
// without its newline.
func (l *LineChannel) Exchange(payload []byte, deadline time.Time, stop func() bool) ([]byte, *Error) {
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
	frame, err := l.communicate(payload, true, deadline, stopped)
	if err != nil {
		c := l.child
		l.child = nil
		err.Cleanup, err.CleanupErr = c.cleanup()
		return nil, err
	}
	return frame, nil
}

// Receive reads the next frame of a streaming child. An interrupted receive
// leaves the child running: the caller must Terminate or Close it.
func (l *LineChannel) Receive(deadline time.Time, stop func() bool) ([]byte, *Error) {
	stopped := func() bool { return stop != nil && stop() }
	if _, err := budget(deadline, stopped()); err != nil {
		return nil, err
	}
	if l.child == nil {
		return nil, ioFailure(io.ErrClosedPipe)
	}
	frame, err := l.communicate(nil, false, deadline, stopped)
	if err != nil && err.Kind == FailureInterrupted {
		// The caller stopped waiting: the child stays for its Terminate or
		// Close, which lets a supervisor reap its own groups (native terminate).
		return nil, err
	}
	if err != nil {
		// Native leaves this to the channel's Drop; Go has none, so a failed
		// receive closes and reaps here, like a failed exchange.
		c := l.child
		l.child = nil
		err.Cleanup, err.CleanupErr = c.cleanup()
		return nil, err
	}
	return frame, nil
}

func (l *LineChannel) readStderr(buffer []byte) *Error {
	c := l.child
	if c.stderr == nil {
		return nil
	}
	_ = c.stderr.SetReadDeadline(time.Now().Add(slice))
	n, err := c.stderr.Read(buffer)
	if n > 0 {
		if n > l.limit-len(l.stderrBytes) {
			return &Error{Kind: FailureOutputLimit, Stream: Stderr}
		}
		l.stderrBytes = append(l.stderrBytes, buffer[:n]...)
	}
	switch {
	case err == io.EOF:
		_ = c.stderr.Close()
		c.stderr = nil
	case err != nil && !errors.Is(err, os.ErrDeadlineExceeded):
		return ioFailure(err)
	}
	return nil
}

// communicate writes the framed payload, if any, and reads one frame.
func (l *LineChannel) communicate(payload []byte, request bool, deadline time.Time, stopped func() bool) ([]byte, *Error) {
	streaming := !request
	input := append(append([]byte{}, payload...), '\n')
	if streaming {
		input = nil
	}
	written := 0
	var output []byte
	if streaming && len(l.pending) != 0 {
		if end := bytes.IndexByte(l.pending, '\n'); end >= 0 {
			if end > l.limit {
				return nil, &Error{Kind: FailureOutputLimit, Stream: Stdout}
			}
			frame := append([]byte{}, l.pending[:end]...)
			l.pending = l.pending[end+1:]
			return frame, nil
		}
		output, l.pending = l.pending, nil
		if len(output) > l.limit {
			return nil, &Error{Kind: FailureOutputLimit, Stream: Stdout}
		}
	}
	c := l.child
	buffer := make([]byte, readChunk)
	for {
		if _, err := budget(deadline, stopped()); err != nil {
			return nil, err
		}
		if err := l.readStderr(buffer); err != nil {
			return nil, err
		}
		if written < len(input) {
			_ = c.stdin.SetWriteDeadline(time.Now().Add(slice))
			n, err := c.stdin.Write(input[written:])
			written += n
			if err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
				return nil, ioFailure(err)
			}
		}
		_ = c.stdout.SetReadDeadline(time.Now().Add(slice))
		n, err := c.stdout.Read(buffer)
		if n > 0 {
			chunk := buffer[:n]
			newline := bytes.IndexByte(chunk, '\n')
			body := chunk
			if newline >= 0 {
				body = chunk[:newline]
			}
			if len(body) > l.limit-len(output) {
				return nil, &Error{Kind: FailureOutputLimit, Stream: Stdout}
			}
			output = append(output, body...)
			if newline >= 0 {
				if written != len(input) || !streaming && newline+1 != n {
					return nil, ioFailure(errUnexpectedResponse)
				}
				if streaming {
					l.pending = append(l.pending, chunk[newline+1:]...)
				}
				return output, nil
			}
		}
		switch {
		case err == io.EOF:
			return nil, ioFailure(io.ErrUnexpectedEOF)
		case err != nil && !errors.Is(err, os.ErrDeadlineExceeded):
			return nil, ioFailure(err)
		}
	}
}

// Close ends stdin, then drains and reaps the child within the deadline;
// stderr in the output is everything the channel kept. Like native's
// close_inner, a streamed tail still held for Receive is not returned.
func (l *LineChannel) Close(deadline time.Time, stop func() bool) (*Output, *Error) {
	stopped := func() bool { return stop != nil && stop() }
	c := l.child
	if c == nil {
		return nil, ioFailure(errors.New("channel is closed"))
	}
	l.child = nil
	_ = c.stdin.Close()
	c.stdin = nil
	output, err := c.observe(nil, deadline, max(0, l.limit-len(l.stderrBytes)), stopped)
	if err != nil {
		err.Cleanup, err.CleanupErr = c.cleanup()
		return nil, err
	}
	output.Stderr = append(l.stderrBytes, output.Stderr...)
	l.stderrBytes = nil
	return output, nil
}

// Terminate asks the owned group to stop, then closes like Close.
func (l *LineChannel) Terminate(deadline time.Time) (*Output, *Error) {
	var signalErr error
	if l.child != nil {
		if l.child.group != NewGroup {
			signalErr = errors.New("termination requires an invocation-owned group")
		} else {
			signalErr = sys.TerminateChildGroup(l.child.cmd.Process.Pid)
		}
	}
	output, err := l.Close(deadline, nil)
	if err != nil && err.Cause == nil && signalErr != nil {
		err.Cause = signalErr
	}
	return output, err
}
