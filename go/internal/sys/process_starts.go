//go:build darwin || linux

package sys

import (
	"context"
	"math"
)

// ProcessStart is one native parent, start-time and state observation.
type ProcessStart struct {
	Parent  int
	Seconds uint64
	State   byte
	// Micros is the start's microseconds within Seconds when Precise is
	// set; only ancestry start order uses it (native process_info.rs).
	Micros  uint32
	Precise bool
	// Ticks is Linux's own start value, in clock ticks since boot. It is fixed
	// for the life of the process, while Seconds and Micros are derived from the
	// wall clock on every read and move when it steps. Zero means that the source
	// has no ticks: macOS, whose stored start does not move, and ps.
	Ticks uint64
	// Terminal is the device of the process's controlling terminal, or zero
	// when it has none or the source did not report it.
	Terminal uint64
	// Exiting marks a Linux process whose main thread has ended (State Z) while
	// other threads remain. The kernel still names it as its children's parent;
	// a zombie with no thread left has none.
	Exiting bool
}

// SameStart reports whether two reads of one PID saw the same start. Ticks
// decide when both reads have them.
func (s ProcessStart) SameStart(other ProcessStart) bool {
	if s.Ticks != 0 && other.Ticks != 0 {
		return s.Ticks == other.Ticks
	}
	return s.Seconds == other.Seconds && s.Micros == other.Micros && s.Precise == other.Precise
}

// StartedAfter orders two processes by ticks when both reads have them, then
// by seconds and micros. When either start has lost its fraction, whole
// seconds decide (native StartOrder::later_than).
func (s ProcessStart) StartedAfter(other ProcessStart) bool {
	if s.Ticks != 0 && other.Ticks != 0 {
		return s.Ticks > other.Ticks
	}
	if s.Precise && other.Precise && s.Seconds == other.Seconds {
		return s.Micros > other.Micros
	}
	return s.Seconds > other.Seconds
}

// HoldsTerminal says whether pid's process group has its controlling terminal,
// also while it is stopped. After Ctrl-Z the shell has taken the terminal back;
// a signal to the program alone leaves it there, and nobody reads what is typed.
// known is false when the process has no terminal or could not be read.
func HoldsTerminal(pid int) (held, known bool) {
	if pid <= 0 || pid > math.MaxInt32 {
		return false, false
	}
	return holdsTerminal(pid)
}

// ReadProcessStarts observes only the requested PIDs. A missing or unreadable
// native source returns false so the caller can try a single bounded ps query.
func ReadProcessStarts(ctx context.Context, pids []int) ([]ProcessStart, bool) {
	if len(pids) == 0 || len(pids) > 257 || ctx.Err() != nil {
		return nil, false
	}
	for _, pid := range pids {
		if pid <= 0 || pid > math.MaxInt32 {
			return nil, false
		}
	}
	return readProcessStarts(ctx, pids)
}

func collectProcessStarts(ctx context.Context, pids []int, read func(int) (ProcessStart, bool)) ([]ProcessStart, bool) {
	starts := make([]ProcessStart, 0, len(pids))
	for _, pid := range pids {
		if ctx.Err() != nil {
			return nil, false
		}
		start, ok := read(pid)
		if !ok {
			if !ProcessGone(pid) {
				return nil, false
			}
			start.State = 'X'
		}
		starts = append(starts, start)
	}
	return starts, ctx.Err() == nil
}
