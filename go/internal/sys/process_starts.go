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
	// Ticks is the Linux /proc/<pid>/stat field 22 start time in kernel clock
	// ticks when HasTicks is set. It is fixed for the life of a process and
	// does not move when the wall clock steps.
	Ticks    uint64
	HasTicks bool
}

// SameStart reports whether two observations describe the same process start.
// On Linux it compares the kernel start ticks, which do not move when the wall
// clock steps; on macOS it compares the stored kernel start time.
func (s ProcessStart) SameStart(other ProcessStart) bool {
	if s.HasTicks != other.HasTicks {
		return false
	}
	if s.HasTicks {
		return s.Ticks == other.Ticks
	}
	if s.Precise != other.Precise {
		return false
	}
	if s.Precise {
		return s.Seconds == other.Seconds && s.Micros == other.Micros
	}
	return s.Seconds == other.Seconds
}

// StartedAfter reports whether s started strictly later than other.
// When both observations carry Linux kernel start ticks, it compares ticks so
// parent-child ordering does not depend on the wall clock.
func (s ProcessStart) StartedAfter(other ProcessStart) bool {
	if s.HasTicks && other.HasTicks {
		return s.Ticks > other.Ticks
	}
	if s.Precise && other.Precise {
		return s.Seconds > other.Seconds || s.Seconds == other.Seconds && s.Micros > other.Micros
	}
	return s.Seconds > other.Seconds
}

// ReadProcessStarts observes only the requested PIDs. A missing or unreadable
// native source returns false so the caller can try a single bounded ps query.
func ReadProcessStarts(ctx context.Context, pids []int) ([]ProcessStart, bool) {
	if !validProcessStartRequest(ctx, pids) {
		return nil, false
	}
	return readProcessStarts(ctx, pids)
}

func validProcessStartRequest(ctx context.Context, pids []int) bool {
	if len(pids) == 0 || len(pids) > 257 || ctx.Err() != nil {
		return false
	}
	for _, pid := range pids {
		if pid <= 0 || pid > math.MaxInt32 {
			return false
		}
	}
	return true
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
