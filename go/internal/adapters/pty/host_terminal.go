//go:build darwin || linux

package pty

import (
	"context"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

// TerminalState is the supervisor's current job and foreground state.
type TerminalState struct {
	Paused bool
	Ended  *ptyprotocol.Exit
	Shell  bool
	// Probe contains the authenticated marker and observed process starts.
	// A kept ended or shell terminal has no live pane incarnation.
	Probe core.EndpointProbe
}

// ReadTerminalState verifies the exact member without attaching.
func ReadTerminalState(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding) (TerminalState, error) {
	return ReadTerminalStateWithRunner(ctx, root, identity, binding, process.Runner{})
}

// ReadTerminalStateWithRunner uses the same verified member path while keeping
// process observations inside the caller's supervised worker group.
func ReadTerminalStateWithRunner(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding, runner ports.Process) (TerminalState, error) {
	member, state, err := openTerminalState(ctx, root, identity, binding, false, runner)
	if err != nil {
		return TerminalState{}, err
	}
	defer member.Close()
	return state, nil
}

var ErrTerminalResumeUnsupported = errors.New("the built-in terminal does not support resume")

// ResumeTerminal sends one resume request only after verifying the member and
// receiving explicit support from the same supervisor.
func ResumeTerminal(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding) error {
	ctx, cancel := context.WithTimeout(ctx, terminalBudget)
	defer cancel()
	member, err := OpenTerminal(ctx, root, identity, binding)
	if err != nil {
		return err
	}
	defer member.Close()
	return member.withDeadline(ctx, func() error {
		caps, err := member.control(ptyprotocol.Control{Tag: ptyprotocol.ControlCapabilities})
		if err != nil {
			return err
		}
		if caps.Tag != ptyprotocol.ReplyCapabilities {
			return errTerminalProtocol
		}
		if !caps.CapResume {
			return ErrTerminalResumeUnsupported
		}
		reply, err := member.control(ptyprotocol.Control{Tag: ptyprotocol.ControlResume})
		if err != nil {
			return err
		}
		if reply.Tag != ptyprotocol.ReplyApplied || !reply.Applied {
			return errTerminalProtocol
		}
		return nil
	})
}

// CloseVerifiedMember asks an authenticated, ended member supervisor to close.
// This control has no authority to stop a running or suspended program.
func CloseVerifiedMember(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding) error {
	ctx, cancel := context.WithTimeout(ctx, terminalBudget)
	defer cancel()
	member, state, err := openTerminalState(ctx, root, identity, binding, false, process.Runner{})
	if err != nil {
		return err
	}
	defer member.Close()
	if state.Ended == nil && !state.Shell {
		return ErrTerminalUnverified
	}
	return member.withDeadline(ctx, func() error {
		reply, err := member.control(ptyprotocol.Control{Tag: ptyprotocol.ControlClose})
		if err != nil {
			return err
		}
		if reply.Tag != ptyprotocol.ReplyApplied || !reply.Applied {
			return errTerminalProtocol
		}
		return nil
	})
}
