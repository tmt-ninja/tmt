//go:build darwin || linux

package verifiedstop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Signal is one of the signals an explicit stop may send (native
// process/runtime.rs StopSignal). Hangup is what closing its terminal sends to
// a plain program; Continue lets a suspended one take its signal.
type Signal int

const (
	Term Signal = iota
	Kill
	Hangup
	Continue
)

func (s Signal) os() os.Signal {
	switch s {
	case Kill:
		return sys.KillSignal
	case Hangup:
		return sys.HangupSignal
	case Continue:
		return sys.ContinueSignal
	}
	return sys.TerminationSignal
}

// Live is native runtime.rs verified_liveness: true while the exact
// incarnation runs, false once it is gone, ErrUnverified for anything else.
func (s Stopper) Live(ctx context.Context, expected runtime.Incarnation) (bool, error) {
	_, alive, err := live(ctx, s.Observer, expected)
	return alive, err
}

// live also returns the incarnation it read, so that a repeated check compares
// live reads after the first match.
func live(ctx context.Context, o observer, expected runtime.Incarnation) (runtime.Incarnation, bool, error) {
	deadline, bounded := ctx.Deadline()
	started := time.Now()
	observation, err := o.Observe(ctx, expected.PID)
	// A read that started before its deadline and finished after it is late
	// (native #7357), decided on the monotonic clock, never from its result.
	// Its result is past its deadline, so it proves nothing.
	if bounded && started.Before(deadline) && !time.Now().Before(deadline) {
		return expected, false, Unverified{Observation: LateRead}
	}
	if err != nil {
		return expected, false, stopError(err)
	}
	switch observation.Match(expected) {
	case runtime.Alive:
		return observation.Incarnation, true, nil
	case runtime.Gone:
		return expected, false, nil
	}
	switch {
	case observation.State == runtime.Suspended:
		return expected, false, Unverified{Observation: StoppedProcess}
	default:
		return expected, false, Unverified{Observation: Unreadable}
	}
}

// Why a stop could not verify the exact incarnation (native runtime.rs
// Unverifiable), named in its refusal.
const (
	LateRead       = "late_read"
	StoppedProcess = "stopped"
	Unreadable     = "unreadable"
)

// Unverified is native StopRuntimeError::Unverified: it matches ErrUnverified
// and names what the read saw.
type Unverified struct{ Observation string }

func (u Unverified) Error() string {
	return "The agent's process incarnation could not be verified (observation: " + u.Observation + ")"
}

func (Unverified) Is(target error) bool { return target == ErrUnverified }

// Send is native runtime.rs request_runtime_signal: the exact incarnation is
// re-verified immediately before its one signal, and whatever cannot be
// verified refuses with no signal. It reports whether the signal was sent; a
// process already gone is not signalled. The caller holds the binding writer
// and has proven the private main process.
func (s Stopper) Send(ctx context.Context, expected runtime.Incarnation, signal Signal) (bool, error) {
	return send(ctx, s.Observer, expected, signal, os.FindProcess)
}

func send(ctx context.Context, o observer, expected runtime.Incarnation, signal Signal,
	find func(int) (*os.Process, error),
) (bool, error) {
	if !expected.Valid() {
		return false, ErrUnverified
	}
	if err := ctx.Err(); err != nil {
		return false, stopError(err)
	}
	// On Linux this pins the target through pidfd before the last observation.
	process, err := find(expected.PID)
	if err != nil {
		return false, err
	}
	defer func() { _ = process.Release() }()
	_, alive, err := live(ctx, o, expected)
	if err != nil || !alive {
		return false, err
	}
	err = process.Signal(signal.os())
	if errors.Is(err, os.ErrProcessDone) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("send %v to verified process %d: %w", signal.os(), expected.PID, err)
	}
	return true, nil
}

// End kills the exact incarnation, also a suspended one, which cannot answer
// any other signal. The caller has proven what the process belongs to.
func (s Stopper) End(ctx context.Context, expected runtime.Incarnation) error {
	process, err := os.FindProcess(expected.PID)
	if err != nil {
		return err
	}
	defer func() { _ = process.Release() }()
	observed, err := s.Observer.Observe(ctx, expected.PID)
	if err != nil {
		return stopError(err)
	}
	switch {
	case !expected.Valid() || observed.State == runtime.Unknown:
		return ErrUnverified
	case observed.State != runtime.Alive && observed.State != runtime.Suspended || !observed.Incarnation.Same(expected):
		return nil
	}
	if err := process.Signal(sys.KillSignal); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return fmt.Errorf("end verified process %d: %w", expected.PID, err)
	}
	return nil
}

// WaitExit is native runtime.rs wait_for_runtime_exit: it observes until the
// exact incarnation is conclusively gone, returning ErrTimedOut once the
// allowance ends and ErrUnverified for evidence that is neither.
func (s Stopper) WaitExit(ctx context.Context, expected runtime.Incarnation, allowance time.Duration) error {
	return waitExit(ctx, s.Observer, expected, time.Now().Add(allowance))
}

func waitExit(ctx context.Context, o observer, expected runtime.Incarnation, deadline time.Time) error {
	for {
		if !time.Now().Before(deadline) {
			return ErrTimedOut
		}
		read, cancel := context.WithDeadline(ctx, deadline)
		seen, alive, err := live(read, o, expected)
		cancel()
		// The allowance ended while the read ran: no conclusive exit, which
		// is a timeout. Any signal that follows re-verifies first.
		var unverified Unverified
		if errors.As(err, &unverified) && unverified.Observation == LateRead {
			return ErrTimedOut
		}
		if err != nil {
			return err
		}
		if !alive {
			return nil
		}
		expected = seen
		wait := min(25*time.Millisecond, time.Until(deadline))
		select {
		case <-ctx.Done():
			return stopError(ctx.Err())
		case <-time.After(max(wait, 0)):
		}
	}
}

// Foreground is native process/terminal.rs foreground: pid's process group
// leads the terminal tty, read without acquiring the tty.
func Foreground(tty string, pid int) bool {
	return sys.TerminalForeground(tty, pid)
}
