//go:build darwin || linux

package pty

import (
	"context"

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
	var text string
	err = member.withDeadline(ctx, func() error {
		reply, err := member.control(ptyprotocol.Control{Tag: ptyprotocol.ControlCapture})
		if err != nil {
			return err
		}
		if reply.Tag != ptyprotocol.ReplyScreen {
			return errTerminalProtocol
		}
		text = reply.Text
		return nil
	})
	return core.BindingActive, text, err
}
