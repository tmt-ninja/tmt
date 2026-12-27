//go:build darwin || linux

package pty

import (
	"context"
	"errors"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"path/filepath"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

// ReadMemberScreen reads through the verified member connection without
// attaching a client or starting a program.
func ReadMemberScreen(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding) (core.BindingEvidence, string, error) {
	ctx, cancel := context.WithTimeout(ctx, terminalBudget)
	defer cancel()
	server := binding.Server
	if server.Host != "pty" || server.PID == 0 || server.PID > 1<<31-1 {
		return core.BindingUnknown, "", ErrTerminalUnverified
	}
	expected := runtime.Incarnation{PID: int(server.PID), Start: server.StartTime}
	seen, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, expected.PID)
	if err != nil {
		return core.BindingUnknown, "", err
	}
	if ctx.Err() != nil {
		return core.BindingUnknown, "", ctx.Err()
	}
	if seen.Match(expected) == runtime.Gone {
		return core.BindingEndpointLost, "", nil
	}
	member, err := OpenTerminal(ctx, root, identity, binding)
	if err != nil {
		return core.BindingUnknown, "", err
	}
	defer member.Close()
	text, err := member.captureScreen(ctx)
	if errors.Is(err, ErrCaptureRefused) {
		err = errTerminalProtocol
	}
	return core.BindingActive, text, err
}

// ErrCaptureRefused is a supervisor answering Capture with anything but its
// screen (native host/pty.rs capture "the supervisor refused capture").
var ErrCaptureRefused = errors.New("the supervisor refused capture")

// captureScreen is one native Control::Capture exchange on an open
// connection: the supervisor must answer with its screen.
func (c *TerminalConnection) captureScreen(ctx context.Context) (string, error) {
	var text string
	err := c.withDeadline(ctx, func() error {
		reply, err := c.control(ptyprotocol.Control{Tag: ptyprotocol.ControlCapture})
		if err != nil {
			return err
		}
		if reply.Tag != ptyprotocol.ReplyScreen {
			return ErrCaptureRefused
		}
		text = reply.Text
		return nil
	})
	return text, err
}

// CapturePane is native host/pty.rs capture for an explicit pane: one
// Capture on a fresh connection to its supervisor, with no identity check
// (the target was resolved before), then the last lines of the screen as
// Rust's str::lines splits it. Zero lines keeps the whole screen.
func CapturePane(ctx context.Context, socket, paneID string, lines uint64) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, terminalBudget)
	defer cancel()
	if !filepath.IsAbs(socket) || !validMember(paneID) || filepath.Base(socket) != paneID+".sock" {
		return "", ErrTerminalUnverified
	}
	client, err := dialMember(ctx, socket, 0)
	if err != nil {
		return "", err
	}
	defer client.Close()
	if err := client.withDeadline(ctx, client.hello); err != nil {
		return "", err
	}
	text, err := client.captureScreen(ctx)
	if err != nil {
		return "", err
	}
	return TailLines(text, lines), nil
}

// TailLines is native capture's tail: zero keeps the screen, otherwise the
// last lines of text.lines() joined with \n.
func TailLines(text string, lines uint64) string {
	if lines == 0 {
		return text
	}
	all := rustLines(text)
	return strings.Join(all[len(all)-int(min(lines, uint64(len(all)))):], "\n")
}

// rustLines is Rust's str::lines: split on \n, strip the \r of a \r\n
// break, and drop the empty piece after a final line ending. A \r with no
// \n after it stays in its line.
func rustLines(text string) []string {
	if text == "" {
		return nil
	}
	parts := strings.Split(text, "\n")
	last := len(parts) - 1
	for i := range last {
		parts[i] = strings.TrimSuffix(parts[i], "\r")
	}
	if parts[last] == "" {
		parts = parts[:last]
	}
	return parts
}

// HostErrorText is native host.rs HostError's Display for a failure of the
// built-in host (:418-437): a condition the host names is "Host driver pty:
// <reason>.", a failed process read is the command's own failure, and a
// supervisor transport failure is "Built-in host: " and Rust's io::Error
// text.
func HostErrorText(err error) string {
	var failure *HostFailure
	if errors.As(err, &failure) {
		return failure.Error()
	}
	return "Built-in host: " + sys.IOErrorText(err)
}

// HostFailure is one condition native's built-in host refuses with a reason
// of its own (host/pty.rs error(), HostError::Evidence), or a failed read of
// the processes it then observes (HostError::Process). It is still
// ErrTerminalUnverified for a caller that asks only whether the terminal
// could be verified.
type HostFailure struct {
	// Reason is native's reason, without its final period.
	Reason string
	// Process is the failed process read, when that is the condition.
	Process *process.CommandFailure
	// IO is a failed look at the supervisor's socket or a failed exchange
	// on its connection (HostError::Pty). It is not unwrapped: a caller
	// that asks only for the unverified terminal learns nothing new.
	IO error
}

func (f *HostFailure) Error() string {
	switch {
	case f.Process != nil:
		return f.Process.Error()
	case f.IO != nil:
		return "Built-in host: " + sys.IOErrorText(f.IO)
	}
	return "Host driver pty: " + f.Reason + "."
}

// SupervisorRefused reports only an explicit refusal of the socket connection.
// A timeout or a failed process check gives no such evidence.
func SupervisorRefused(err error) bool {
	var cause *HostFailure
	return errors.As(err, &cause) && sys.SocketConnectionRefused(cause.IO)
}

func (f *HostFailure) Is(target error) bool { return target == ErrTerminalUnverified }

func (f *HostFailure) Unwrap() error {
	if f.Process != nil {
		return f.Process
	}
	return nil
}

func hostEvidence(reason string) error { return &HostFailure{Reason: reason} }
