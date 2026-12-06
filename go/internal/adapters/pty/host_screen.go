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

// HostErrorText is native host.rs HostError::Pty Display for a built-in
// supervisor transport failure: "Built-in host: " and Rust's io::Error text.
func HostErrorText(err error) string {
	return "Built-in host: " + sys.IOErrorText(err)
}
