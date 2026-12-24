//go:build darwin || linux

package pty

import (
	"context"
	"errors"
	"os"
	"slices"
	"strconv"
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
	// treeBudget bounds the one read of the whole process table. It starts ps,
	// which takes 0.4 s on a quiet Mac and seconds on a busy one.
	treeBudget = 10 * time.Second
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
	// Seen names, by process number and start, all that a person is asked
	// about: the supervisor, the program in its terminal and what that started.
	// What those start in turn belongs to them.
	Seen []string
	tree []runtime.TerminalProcess
}

func (p *TerminalPrograms) see(server core.ServerEvidence) {
	name := func(process runtime.Incarnation) string { return strconv.Itoa(process.PID) + " " + process.Start }
	p.Seen = []string{name(runtime.Incarnation{PID: int(server.PID), Start: server.StartTime})}
	for i, process := range p.tree {
		if i == 0 || process.Job {
			p.Seen = append(p.Seen, name(process.Incarnation))
		}
	}
}

// newSince: something runs that is not in seen. Less than that is no change.
func (p *TerminalPrograms) newSince(seen []string) bool {
	return slices.ContainsFunc(p.Seen, func(process string) bool { return !slices.Contains(seen, process) })
}

// ErrHostBusy: this computer took too long to list its processes. That is no
// silent supervisor, which a person may agree to end.
var ErrHostBusy = errors.New("this computer is too busy to list its processes")

// ErrCallerInside: a process cannot end the terminal it runs in.
var ErrCallerInside = errors.New("this command runs in that terminal")

// ProgramsChanged: something runs in the terminal that was not there when its
// programs were read, so nobody agreed to its end.
type ProgramsChanged struct{ Now TerminalPrograms }

func (e *ProgramsChanged) Error() string {
	if len(e.Now.Jobs) == 0 {
		return "another program runs there now"
	}
	return strings.Join(e.Now.Jobs, ", ") + " runs there now"
}

func terminalStopper() verifiedstop.Stopper {
	return verifiedstop.Stopper{Observer: runtime.Observer{Process: process.Runner{}}}
}

// ReadTerminalPrograms tells what an end of the terminal's program would end.
// Only the recorded supervisor, by its PID and start, and its descendants on
// the terminal it opened are the member's.
func ReadTerminalPrograms(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding) (TerminalPrograms, error) {
	var programs TerminalPrograms
	member, state, err := openTerminalState(ctx, root, identity, binding, false, process.Runner{})
	switch {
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
	if err := liveSupervisor(ctx, binding); err != nil {
		return programs, err
	}
	tree, err := readTree(ctx, runtime.Observer{Process: process.Runner{}}, int(binding.Server.PID))
	if err != nil {
		return programs, err
	}
	if !programs.Silent && (len(tree) == 0 || !programs.Kept && uint64(tree[0].PID) != binding.PanePID) {
		return programs, ErrTerminalUnverified
	}
	programs.tree, programs.Jobs = tree, runtime.JobNames(tree)
	programs.see(binding.Server)
	programs.Inside = slices.ContainsFunc(tree, func(process runtime.TerminalProcess) bool { return process.PID == os.Getpid() })
	// The tree hangs from the same supervisor before and after it was read.
	return programs, liveSupervisor(ctx, binding)
}

func readTree(ctx context.Context, observer runtime.Observer, supervisor int) ([]runtime.TerminalProcess, error) {
	ctx, cancel := context.WithTimeout(ctx, treeBudget)
	defer cancel()
	tree, err := observer.TerminalTree(ctx, supervisor)
	if errors.Is(err, context.DeadlineExceeded) {
		err = ErrHostBusy
	}
	return tree, err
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
// terminal: a shell or an agent, and what it started there. It ends only what is
// in seen, from an earlier read, and refuses with ProgramsChanged when there is
// more. The supervisor reports the end; the member's binding is unchanged.
func EndTerminalProgram(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding, seen []string) error {
	programs, err := ReadTerminalPrograms(ctx, root, identity, binding)
	switch {
	case err != nil:
		return err
	case programs.Ended:
		return nil
	case programs.Silent:
		return context.DeadlineExceeded
	case programs.Inside:
		return ErrCallerInside
	case programs.newSince(seen):
		return &ProgramsChanged{Now: programs}
	}
	stopper, first := terminalStopper(), programs.tree[0].Incarnation
	// A paused program answers no hangup; the end below still ends it.
	if _, err := stopper.Send(ctx, first, verifiedstop.Hangup); err != nil && !errors.Is(err, verifiedstop.ErrUnverified) {
		return err
	}
	if !waitTerminalEnded(ctx, root, identity, binding, hangupAllowance) {
		if err := stopper.End(ctx, first); err != nil {
			return err
		}
		if !waitTerminalEnded(ctx, root, identity, binding, killAllowance) {
			return ErrTerminalUnverified
		}
	}
	return endLeftBehind(ctx, stopper, programs.tree[1:])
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
		failed = errors.Join(failed, stopper.End(ctx, process.Incarnation))
	}
	return failed
}

// EndSilentTerminal ends a terminal whose supervisor does not answer: first
// the supervisor, then what it left on the terminal. The member's terminal is
// gone afterwards; its record stays. One that answers after all keeps its
// terminal, and only what runs in it ends. seen is as for EndTerminalProgram.
func EndSilentTerminal(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding, seen []string) error {
	programs, err := ReadTerminalPrograms(ctx, root, identity, binding)
	if err != nil {
		return err
	}
	if !programs.Silent {
		return EndTerminalProgram(ctx, root, identity, binding, seen)
	}
	if programs.Inside {
		return ErrCallerInside
	}
	if programs.newSince(seen) {
		return &ProgramsChanged{Now: programs}
	}
	stopper := terminalStopper()
	supervisor := runtime.Incarnation{PID: int(binding.Server.PID), Start: binding.Server.StartTime}
	if err := stopper.End(ctx, supervisor); err != nil {
		return err
	}
	if err := stopper.WaitExit(ctx, supervisor, killAllowance); err != nil {
		return err
	}
	return endLeftBehind(ctx, stopper, programs.tree)
}
