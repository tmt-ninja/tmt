package ops

import (
	"math"
	"time"
)

// frameClock is when the painted frame's time-dependent text next changes:
// Rust's frame_clocks (board/view/header.rs) kept as one deadline. Each
// formatter that writes text derived from the clock reports when that text
// changes; an idle tick before the earliest of them paints nothing.
type frameClock struct{ deadline uint64 }

// clockNever: nothing shown depends on the clock.
const clockNever = math.MaxUint64

// begin starts a frame painted at now. Until every clock-derived surface
// reports its change (#7784), a frame holds for at most a second.
func (c *frameClock) begin(now uint64) { c.deadline = now + 1000 }

// changesAt: text on this frame changes at ms (a wall-clock millisecond).
// A moment already past means the next tick repaints.
func (c *frameClock) changesAt(ms uint64) {
	c.deadline = min(c.deadline, ms)
}

// changesEvery: text counted from start in steps of period changes at the
// next step after now; before start, it changes at start.
func (c *frameClock) changesEvery(now, start, period uint64) {
	if period == 0 {
		return
	}
	if now < start {
		c.changesAt(start)
		return
	}
	c.changesAt(now + period - (now-start)%period)
}

// due: the frame painted before now may no longer match the clock.
func (c *frameClock) due(now uint64) bool { return now >= c.deadline }

// Tick reports whether anything shown depends on time and changed since the
// last frame, so an idle second paints nothing.
func (b *BoardSession) Tick(now time.Time) bool {
	return b.app.clock.due(uint64(now.UnixMilli()))
}
