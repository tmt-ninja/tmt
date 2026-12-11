//go:build darwin || linux

package process

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// LineSession owns one child and one ordered request/response stream.
// Its caller serializes exchanges. There is no retry or background reader.
type LineSession struct {
	child           *os.Process
	in, out, stderr *os.File
	limit           int
	stderrBytes     int
}

// StartLineSession starts an absolute executable in a fresh process group.
func StartLineSession(ctx context.Context, path string, args, env []string, limit int) (*LineSession, error) {
	if !filepath.IsAbs(path) || limit <= 0 {
		return nil, errors.New("line session requires an absolute executable and a positive frame bound")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cmd := exec.Command(path, args...)
	cmd.Env = append([]string{}, env...)
	sys.OwnProcessGroup(cmd)
	childIn, in, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer childIn.Close()
	out, childOut, err := os.Pipe()
	if err != nil {
		in.Close()
		return nil, err
	}
	defer childOut.Close()
	stderr, childErr, err := os.Pipe()
	if err != nil {
		in.Close()
		out.Close()
		return nil, err
	}
	defer childErr.Close()
	session := &LineSession{in: in, out: out, stderr: stderr, limit: limit}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = childIn, childOut, childErr
	if err := ctx.Err(); err != nil {
		session.closePipes()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		session.closePipes()
		return nil, fmt.Errorf("%w: %w", ErrChildNotStarted, err)
	}
	session.child = cmd.Process
	return session, nil
}

// Exchange sends one bounded payload and returns one reply without its newline.
// Once I/O begins a transport failure closes the session.
func (s *LineSession) Exchange(ctx context.Context, payload []byte) ([]byte, error) {
	if s.child == nil {
		return nil, io.ErrClosedPipe
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(payload) > s.limit || bytes.IndexByte(payload, '\n') >= 0 {
		return nil, errors.New("one bounded newline-free frame is required")
	}
	input := append(bytes.Clone(payload), '\n')
	var output []byte
	var chunk [8192]byte
	for {
		if err := ctx.Err(); err != nil {
			return nil, s.abort(err)
		}
		in := s.in
		if len(input) == 0 {
			in = nil
		}
		ready, err := sys.ChildPipesReady(s.out, s.stderr, in, linePollTimeout(ctx))
		if err != nil {
			return nil, s.abort(err)
		}
		if ready[1] {
			if err := s.drainStderr(chunk[:]); err != nil {
				return nil, s.abort(err)
			}
		}
		if ready[2] {
			// PIPE_BUF's POSIX minimum bounds a single write to a ready pipe.
			n, retry, err := sys.StdioWrite(s.in, input[:min(512, len(input))])
			if err != nil {
				return nil, s.abort(err)
			}
			if !retry && n == 0 {
				return nil, s.abort(io.ErrShortWrite)
			}
			input = input[n:]
		}
		if !ready[0] {
			continue
		}
		n, retry, err := sys.StdioRead(s.out, chunk[:])
		if err != nil {
			return nil, s.abort(err)
		}
		if retry {
			continue
		}
		if n == 0 {
			return nil, s.abort(io.ErrUnexpectedEOF)
		}
		body, remainder, newline := bytes.Cut(chunk[:n], []byte{'\n'})
		if len(body) > s.limit-len(output) {
			return nil, s.abort(fmt.Errorf("stdout: %w", ErrOutputLimit))
		}
		output = append(output, body...)
		if newline {
			if len(input) != 0 || len(remainder) != 0 {
				return nil, s.abort(errors.New("unexpected output outside the response frame"))
			}
			if err := ctx.Err(); err != nil {
				return nil, s.abort(err)
			}
			return output, nil
		}
	}
}

// Close lets the child see EOF, then reaps it within the cleanup bound.
// A child that stalls or exceeds the remaining stream bounds is terminated.
func (s *LineSession) Close() error {
	if s.child == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = s.in.Close()
	s.in = nil
	var chunk [8192]byte
	outBytes := 0
	for s.out != nil || s.stderr != nil {
		if err := ctx.Err(); err != nil {
			return s.abort(err)
		}
		ready, err := sys.ChildPipesReady(s.out, s.stderr, nil, linePollTimeout(ctx))
		if err != nil {
			return s.abort(err)
		}
		if ready[1] {
			if err := s.drainStderr(chunk[:]); err != nil {
				return s.abort(err)
			}
		}
		if ready[0] {
			n, retry, err := sys.StdioRead(s.out, chunk[:])
			if err != nil {
				return s.abort(err)
			}
			if !retry && n == 0 {
				s.out.Close()
				s.out = nil
			}
			outBytes += n
			if outBytes > s.limit {
				return s.abort(fmt.Errorf("stdout: %w", ErrOutputLimit))
			}
		}
	}
	_, err := sys.WaitChild(ctx, s.child)
	if errors.Is(err, context.DeadlineExceeded) {
		return s.abort(err)
	}
	if err != nil {
		_ = s.child.Release()
		err = errors.Join(ErrChildCleanupUnconfirmed, err)
	}
	s.child = nil
	return err
}

func linePollTimeout(ctx context.Context) time.Duration {
	const pulse = 25 * time.Millisecond
	if deadline, ok := ctx.Deadline(); ok {
		return max(0, min(pulse, time.Until(deadline)))
	}
	return pulse
}

func (s *LineSession) drainStderr(chunk []byte) error {
	n, retry, err := sys.StdioRead(s.stderr, chunk)
	if err != nil || retry {
		return err
	}
	if n == 0 {
		s.stderr.Close()
		s.stderr = nil
	}
	s.stderrBytes += n
	if s.stderrBytes > s.limit {
		return fmt.Errorf("stderr: %w", ErrOutputLimit)
	}
	return nil
}

func (s *LineSession) closePipes() {
	for _, f := range []*os.File{s.in, s.out, s.stderr} {
		if f != nil {
			_ = f.Close()
		}
	}
	s.in, s.out, s.stderr = nil, nil, nil
}

func (s *LineSession) abort(cause error) error {
	s.closePipes()
	child := s.child
	s.child = nil
	return (Runner{}).stop(child, cause)
}
