//go:build darwin || linux

package pty

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/verifiedstop"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

const (
	// hangupAllowance is what a program may take to end after the hangup, and
	// killAllowance what the kernel may take after the kill.
	hangupAllowance = 2 * time.Second
	killAllowance   = 5 * time.Second
	// programsBudget bounds the four process reads that tell what runs in a
	// terminal. A busy computer takes longer than terminalBudget for them.
	programsBudget = 10 * time.Second
)

// TerminalPrograms is what runs in a member's built-in terminal.
type TerminalPrograms struct {
	Ended bool
	// Silent: the supervisor did not answer; Jobs may be missing.
	Silent bool
	// Kept: a shell opened after the member's program ended.
	Kept bool
	// Jobs are the programs that a shell in the terminal runs.
	Jobs []string
	// Inside: this process itself runs in the terminal.
	Inside bool
	tree   []runtime.TerminalProcess
}

// ErrCallerInside: a process cannot end the terminal it runs in.
var ErrCallerInside = errors.New("this command runs in that terminal")

// ProgramsRunning: the shell runs programs that nobody agreed to end.
type ProgramsRunning struct{ Names []string }

func (e *ProgramsRunning) Error() string {
	return strings.Join(e.Names, ", ") + " runs in the shell"
}

func terminalStopper() verifiedstop.Stopper {
	return verifiedstop.Stopper{Observer: runtime.Observer{Process: process.Runner{}}}
}

// ReadTerminalPrograms tells what an end of the terminal's program would end.
// Only the recorded supervisor, by its PID and start, and its descendants on
// the terminal it opened are the member's.
func ReadTerminalPrograms(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding) (TerminalPrograms, error) {
	var programs TerminalPrograms
	read, cancel := context.WithTimeout(ctx, programsBudget)
	defer cancel()
	member, state, err := openTerminalState(read, root, identity, binding, false, process.Runner{})
	for terminalUnread(err) && read.Err() == nil {
		member, state, err = openTerminalState(read, root, identity, binding, false, process.Runner{})
	}
	switch {
	case terminalUnread(err) || err != nil && read.Err() != nil:
		return programs, ErrHostBusy
	case TerminalSilent(err):
		programs.Silent = true
	case err != nil:
		return programs, err
	default:
		_ = member.Close()
		if programs.Ended, programs.Kept = state.Ended != nil, state.Shell; programs.Ended {
			return programs, nil
		}
	}
	late := func(err error) error {
		if err != nil && read.Err() != nil {
			return ErrHostBusy
		}
		return err
	}
	if err := liveSupervisor(read, binding); err != nil {
		return programs, late(err)
	}
	observer := runtime.Observer{Process: process.Runner{}}
	tree, err := observer.TerminalTree(read, int(binding.Server.PID))
	if err != nil {
		return programs, late(err)
	}
	if !programs.Silent && (len(tree) == 0 || !programs.Kept && uint64(tree[0].PID) != binding.PanePID) {
		return programs, ErrTerminalUnverified
	}
	programs.tree, programs.Jobs = tree, runtime.JobNames(tree)
	programs.Inside = slices.ContainsFunc(tree, func(process runtime.TerminalProcess) bool { return process.PID == os.Getpid() })
	// The tree hangs from the same supervisor before and after it was read.
	return programs, late(liveSupervisor(read, binding))
}

func liveSupervisor(ctx context.Context, binding core.Binding) error {
	server := binding.Server
	if server.Host != "pty" || server.PID == 0 || server.PID > 1<<31-1 {
		return ErrTerminalUnverified
	}
	expected := runtime.Incarnation{PID: int(server.PID), Start: server.StartTime}
	observed, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, expected.PID)
	switch {
	case err != nil || !expected.Valid() || observed.State == runtime.Unknown:
		return ErrTerminalUnverified
	case observed.State != runtime.Alive && observed.State != runtime.Suspended || !observed.Incarnation.Same(expected):
		return ErrTerminalEndpointLost
	}
	return nil
}

// EndTerminalProgram ends what runs in the member's terminal and keeps the
// terminal: a shell or an agent, and what it started there. Without force it
// refuses to end a shell that runs a program. The supervisor reports the end;
// the member's binding is unchanged.
func EndTerminalProgram(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding, force bool) error {
	programs, err := ReadTerminalPrograms(ctx, root, identity, binding)
	if err == nil && programs.Silent {
		// It answered before; on a busy computer one answer can come too late.
		programs, err = ReadTerminalPrograms(ctx, root, identity, binding)
	}
	switch {
	case err != nil:
		return err
	case programs.Ended:
		return nil
	case programs.Silent:
		return context.DeadlineExceeded
	case programs.Inside:
		return ErrCallerInside
	case !force && len(programs.Jobs) > 0:
		return &ProgramsRunning{Names: programs.Jobs}
	}
	stopper, first := terminalStopper(), programs.tree[0].Incarnation
	// A paused program answers no hangup; the end below still ends it.
	if err := hangUp(ctx, stopper, first); err != nil && !errors.Is(err, verifiedstop.ErrUnverified) {
		return err
	}
	if !waitTerminalEnded(ctx, root, identity, binding, hangupAllowance) {
		if err := endProcess(ctx, stopper, first); err != nil {
			return err
		}
		if !waitTerminalEnded(ctx, root, identity, binding, killAllowance) {
			return ErrTerminalUnverified
		}
	}
	return endLeftBehind(ctx, stopper, programs.tree[1:])
}

// hangUp and endProcess prove the process right before the signal. Without a
// limit of its own that read gets 1 s, which a busy host exceeds, and an end
// would stop halfway.
func hangUp(ctx context.Context, stopper verifiedstop.Stopper, process runtime.Incarnation) error {
	ctx, cancel := context.WithTimeout(ctx, terminalBudget)
	defer cancel()
	_, err := stopper.Send(ctx, process, verifiedstop.Hangup)
	return err
}

func endProcess(ctx context.Context, stopper verifiedstop.Stopper, process runtime.Incarnation) error {
	ctx, cancel := context.WithTimeout(ctx, terminalBudget)
	defer cancel()
	return stopper.End(ctx, process)
}

func waitTerminalEnded(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding, allowance time.Duration) bool {
	for until := time.Now().Add(allowance); ; {
		if state, err := ReadTerminalState(ctx, root, identity, binding); err == nil && state.Ended != nil {
			return true
		}
		if ctx.Err() != nil || time.Now().After(until) {
			return false
		}
		select {
		case <-ctx.Done():
		case <-time.After(settlePoll):
		}
	}
}

// endLeftBehind ends what was on the terminal and outlived its hangup.
func endLeftBehind(ctx context.Context, stopper verifiedstop.Stopper, tree []runtime.TerminalProcess) error {
	var failed error
	for _, process := range tree {
		if process.Left {
			continue // It chose to outlive the terminal.
		}
		failed = errors.Join(failed, endProcess(ctx, stopper, process.Incarnation))
	}
	return failed
}

// EndSilentTerminal ends a terminal whose supervisor does not answer: first
// the supervisor, then what it left on the terminal. The member's terminal is
// gone afterwards; its record stays. One that answers after all keeps its
// terminal, and only what runs in it ends.
func EndSilentTerminal(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding) error {
	programs, err := ReadTerminalPrograms(ctx, root, identity, binding)
	if err != nil {
		return err
	}
	if !programs.Silent {
		return EndTerminalProgram(ctx, root, identity, binding, true)
	}
	if programs.Inside {
		return ErrCallerInside
	}
	stopper := terminalStopper()
	supervisor := runtime.Incarnation{PID: int(binding.Server.PID), Start: binding.Server.StartTime}
	if err := endProcess(ctx, stopper, supervisor); err != nil {
		return err
	}
	if err := stopper.WaitExit(ctx, supervisor, killAllowance); err != nil {
		return err
	}
	return endLeftBehind(ctx, stopper, programs.tree)
}
