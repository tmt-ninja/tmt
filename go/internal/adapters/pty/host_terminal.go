//go:build darwin || linux

package pty

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

// TerminalState is the supervisor's current job and foreground state.
type TerminalState struct {
	Paused    bool
	Ended     *ptyprotocol.Exit
	Shell     bool
	KeyIdleMs *uint64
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

// settlePoll is native host/pty.rs CLOSE_POLL.
const settlePoll = 50 * time.Millisecond

// SettleEndedProgram is native host/pty.rs settle_ended_program: after a
// stop, it waits until the supervisor no longer reports the binding's
// program running (ended, a shell, or another supervisor or launcher), or
// until ctx ends. Advisory: the close that follows decides on its own.
func SettleEndedProgram(ctx context.Context, root home.Root, binding core.Binding) {
	path := filepath.Join(root.Dir, "pty", binding.PaneID+".sock")
	if binding.Server.Host != "pty" || !filepath.IsAbs(root.Dir) || !validMember(binding.PaneID) ||
		binding.Server.Socket != path || binding.Server.PID == 0 || binding.Server.PID > (1<<31)-1 {
		return
	}
	for {
		running := false
		if client, err := dialMember(ctx, path, binding.Server.PID); err == nil {
			_ = client.withDeadline(ctx, func() error {
				if err := client.hello(); err != nil {
					return err
				}
				state, err := client.control(ptyprotocol.Control{Tag: ptyprotocol.ControlInspect})
				if err != nil || state.Tag != ptyprotocol.ReplyState {
					return errors.Join(err, errTerminalProtocol)
				}
				running = state.Ended == nil && !state.Shell && uint64(state.SupervisorPID) == binding.Server.PID &&
					uint64(state.PanePID) == binding.PanePID
				return nil
			})
			_ = client.Close()
		}
		if !running {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(settlePoll):
		}
	}
}

// leftProgramLimit bounds the wait for a stopped agent's launcher to end.
const leftProgramLimit = 2 * time.Second

// LeftMember is what became of the terminal that a member moved out of.
type LeftMember uint8

const (
	// LeftUnproven stays open, and nothing proves which process holds it.
	LeftUnproven LeftMember = iota
	// LeftOpen stays open, and its recorded supervisor still holds it.
	LeftOpen
	LeftClosed
	// LeftShell stays open for the shell that a person opened there.
	LeftShell
	// LeftTaken has another binding or a new program: it is no leftover.
	LeftTaken
)

// CloseLeftMember ends the terminal that a member has moved out of, with the
// program it ran. The end of that program is waited for first: an answer that
// still names it while it ends proves nothing (#8995). The same connection
// then proves that the terminal is still the one of this binding and closes it.
func CloseLeftMember(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding) LeftMember {
	settle, cancel := context.WithTimeout(ctx, leftProgramLimit)
	SettleEndedProgram(settle, root, binding)
	cancel()
	connect, cancel := context.WithTimeout(ctx, terminalBudget)
	defer cancel()
	member, state, err := openTerminalState(connect, root, identity, binding, false, process.Runner{})
	if TerminalStarting(err) {
		return LeftTaken
	}
	if err != nil {
		if probe, _, err := ProbeMember(ctx, root, binding); err == nil {
			if proof, _ := core.EvaluateBinding(identity, &binding, probe); proof == core.BindingMarkerMismatch {
				return LeftTaken
			}
		}
		return leftSupervisor(ctx, binding)
	}
	defer member.Close()
	if state.Shell {
		return LeftShell
	}
	// A lost reply is not a failure: the end of the supervisor decides.
	_ = member.withDeadline(connect, func() error {
		_, err := member.control(ptyprotocol.Control{Tag: ptyprotocol.ControlClose})
		return err
	})
	if AwaitClosed(ctx, binding) == nil {
		return LeftClosed
	}
	return leftSupervisor(ctx, binding)
}

// leftSupervisor says whether the recorded supervisor itself still runs. Its
// number alone can belong to another program by now.
func leftSupervisor(ctx context.Context, binding core.Binding) LeftMember {
	recorded := runtime.Incarnation{PID: int(binding.Server.PID), Start: binding.Server.StartTime}
	observed, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, recorded.PID)
	if err != nil || recorded.Start == "" {
		return LeftUnproven
	}
	switch observed.Match(recorded) {
	case runtime.Gone:
		return LeftClosed
	case runtime.Alive:
		return LeftOpen
	}
	return LeftUnproven
}

// ClearMemberBinding is native conditional_clear on a built-in member: the
// exact authenticated member clears its marker only while it still
// advertises this binding; the supervisor compares the key again.
func ClearMemberBinding(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, terminalBudget)
	defer cancel()
	member, _, err := openTerminalState(ctx, root, identity, binding, false, process.Runner{})
	if err != nil {
		return false, err
	}
	defer member.Close()
	var applied bool
	err = member.withDeadline(ctx, func() error {
		reply, err := member.control(ptyprotocol.Control{Tag: ptyprotocol.ControlClear, Key: string(binding.ID)})
		if err != nil {
			return err
		}
		if reply.Tag != ptyprotocol.ReplyApplied {
			return errTerminalProtocol
		}
		applied = reply.Applied
		return nil
	})
	return applied, err
}

// closeRemovedWait is native host/pty.rs CLOSE_WAIT.
const closeRemovedWait = 3 * time.Second

// CloseRemovedMember is native host/pty.rs close_removed (close_terminal):
// the kept terminal of a member whose identity was just removed closes when
// its supervisor, still the recorded server process, grants close; then the
// supervisor's end is awaited. No marker is required: the removal already
// committed. Advisory for the caller.
func CloseRemovedMember(ctx context.Context, root home.Root, binding core.Binding) error {
	server := binding.Server
	path := filepath.Join(root.Dir, "pty", binding.PaneID+".sock")
	if server.Host != "pty" || !filepath.IsAbs(root.Dir) || !validMember(binding.PaneID) || server.Socket != path ||
		server.PID == 0 || server.PID > (1<<31)-1 {
		return ErrTerminalUnverified
	}
	connect, cancel := context.WithTimeout(ctx, terminalBudget)
	if client, err := dialMember(connect, path, server.PID); err == nil {
		// A lost reply is not a failure here: the wait below decides.
		_ = client.withDeadline(connect, func() error {
			if err := client.hello(); err != nil {
				return err
			}
			caps, err := client.control(ptyprotocol.Control{Tag: ptyprotocol.ControlCapabilities})
			if err != nil || caps.Tag != ptyprotocol.ReplyCapabilities || !caps.CapClose {
				return errors.Join(err, errTerminalProtocol)
			}
			_, err = client.control(ptyprotocol.Control{Tag: ptyprotocol.ControlClose})
			return err
		})
		_ = client.Close()
	}
	cancel()
	return AwaitClosed(ctx, binding)
}

// AwaitClosed waits, up to closeRemovedWait, until the supervisor of a terminal
// that was asked to close has ended. Until then it hangs up what still runs
// there and answers nobody, so its member looks like one on a silent host.
func AwaitClosed(ctx context.Context, binding core.Binding) error {
	server := binding.Server
	wait, stop := context.WithTimeout(ctx, closeRemovedWait)
	defer stop()
	observer := runtime.Observer{Process: process.Runner{}}
	recorded := runtime.Incarnation{PID: int(server.PID), Start: server.StartTime}
	for {
		observed, err := observer.Observe(wait, recorded.PID)
		if err == nil {
			switch observed.Match(recorded) {
			case runtime.Gone:
				return nil
			case runtime.Alive:
				recorded = observed.Incarnation // later checks compare live reads
			}
		}
		select {
		case <-wait.Done():
			return ErrTerminalUnverified
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// StopKeys is native host/pty.rs stop_keys: whether this member's supervisor
// types tmt stop quit keys (#7252). An older supervisor refuses the unknown
// Features probe, which reads as no.
func StopKeys(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding) bool {
	member, err := OpenTerminal(ctx, root, identity, binding)
	if err != nil {
		return false
	}
	defer member.Close()
	var bits uint32
	err = member.withDeadline(ctx, func() error {
		reply, err := member.control(ptyprotocol.Control{Tag: ptyprotocol.ControlFeatures})
		if err != nil || reply.Tag != ptyprotocol.ReplyFeatures {
			return errTerminalProtocol
		}
		bits = reply.Features
		return nil
	})
	return err == nil && bits&ptyprotocol.FeatureStopKeys != 0
}

// StopKey is native host/pty.rs stop_key: one quit key through the member's
// supervisor, which proves the exact process leads the terminal's foreground
// first. Any result but Typed typed nothing.
func StopKey(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding,
	process runtime.Incarnation, key ptyprotocol.StopKey, command string,
) (ptyprotocol.StopKeyResult, error) {
	member, err := OpenTerminal(ctx, root, identity, binding)
	if err != nil {
		return 0, err
	}
	defer member.Close()
	var result ptyprotocol.StopKeyResult
	err = member.withDeadline(ctx, func() error {
		reply, err := member.control(ptyprotocol.Control{Tag: ptyprotocol.ControlStopKey,
			MemberPID: uint64(process.PID), MemberStart: process.Start, StopKey: key, Command: command})
		if err != nil {
			return err
		}
		if reply.Tag != ptyprotocol.ReplyStopKeyed {
			return errors.New("the supervisor did not answer the stop key")
		}
		result = reply.StopKeyed
		return nil
	})
	return result, err
}
