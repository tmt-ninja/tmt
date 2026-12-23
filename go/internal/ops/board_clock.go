package ops

import (
	"math"
	"time"
)

// frameClock is when the painted frame's time-dependent text next changes:
// Rust's frame_clocks (board/view/header.rs) kept as one deadline. Each
// formatter that writes text derived from the clock reports when that text
// changes; an idle tick before the earliest of them paints nothing.
type frameClock struct {
	deadline uint64
	// marks are surfaces whose text follows the clock in ways no single
	// step describes (projected percents); each tick computes them again
	// and a changed one repaints, as Rust's time_marks did.
	marks []clockMark
	// reading: a mark's text is being computed; what that computation
	// reports is not the painted frame's, so it is ignored.
	reading bool
}

type clockMark struct {
	text func(now uint64) string
	was  string
}

// clockNever: nothing shown depends on the clock.
const clockNever = math.MaxUint64

func (c *frameClock) begin() { c.deadline, c.marks = clockNever, c.marks[:0] }

// mark: text(now) is shown; a tick where it reads differently repaints.
func (c *frameClock) mark(now uint64, text func(now uint64) string) {
	if c != nil && !c.reading {
		c.marks = append(c.marks, clockMark{text: text, was: c.read(text, now)})
	}
}

// shown marks text already computed for this frame: was is text(now).
func (c *frameClock) shown(was string, text func(now uint64) string) {
	if c != nil && !c.reading {
		c.marks = append(c.marks, clockMark{text: text, was: was})
	}
}

// marking: a mark added now would be kept (not while a mark is read).
func (c *frameClock) marking() bool { return c != nil && !c.reading }

// read computes a mark's text with reports from inside it ignored.
func (c *frameClock) read(text func(now uint64) string, now uint64) string {
	reading := c.reading
	c.reading = true
	defer func() { c.reading = reading }()
	return text(now)
}

// changesAt: text on this frame changes at ms (a wall-clock millisecond).
// A moment already past means the next tick repaints.
func (c *frameClock) changesAt(ms uint64) {
	if c != nil && !c.reading {
		c.deadline = min(c.deadline, ms)
	}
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
func (c *frameClock) due(now uint64) bool {
	if now >= c.deadline {
		return true
	}
	for _, mark := range c.marks {
		if c.read(mark.text, now) != mark.was {
			return true
		}
	}
	return false
}

// Tick reports whether anything shown depends on time and changed since the
// last frame, so an idle second paints nothing.
func (b *BoardSession) Tick(now time.Time) bool {
	noted := b.app.reload.takeNoted()
	return b.app.clock.due(uint64(now.UnixMilli())) || noted
}

// ageUnit is the step requestAge counts an elapsed d in: seconds, then
// minutes, hours and days.
func ageUnit(d uint64) uint64 {
	switch {
	case d < 60_000:
		return 1000
	case d < 3_600_000:
		return 60_000
	case d < 86_400_000:
		return 3_600_000
	}
	return 86_400_000
}

// since: text counting the time since at in steps of unit changes at the
// next step. A nil clock (text outside a frame) reports nothing.
func (c *frameClock) since(now, at, unit uint64) {
	if c == nil || unit == 0 {
		return
	}
	if now < at {
		c.changesAt(at + unit)
		return
	}
	c.changesAt(now + unit - (now-at)%unit)
}

// until: text counting down to at in steps of unit changes when the
// remainder drops below its current step.
func (c *frameClock) until(now, at, unit uint64) {
	// Under a whole step the text already reads zero and stays.
	if c == nil || unit == 0 || now >= at || at-now < unit {
		return
	}
	c.changesAt(now + (at-now)%unit + 1)
}

// untilCeil: text counting down to at in whole steps rounded up, never
// below one step, changes when the remainder reaches the step below.
func (c *frameClock) untilCeil(now, at, unit uint64) {
	if c == nil || unit == 0 || now >= at || at-now <= unit {
		return
	}
	rest := (at - now) % unit
	if rest == 0 {
		rest = unit
	}
	c.changesAt(now + rest)
}

// age is requestAge(now, at), reporting when its text changes.
func (c *frameClock) age(now, at uint64) string {
	elapsed := uint64(0)
	if now > at {
		elapsed = now - at
	}
	c.since(now, at, ageUnit(elapsed))
	return requestAge(now, at)
}

// stamp is entryStamp: a known source clock as presentation, reporting when
// its age text changes.
func (c *frameClock) stamp(label string, atMS *uint64) string {
	if atMS == nil {
		return label
	}
	age := ageStamp(c.age(nowMS(), *atMS))
	if label == "" {
		return age
	}
	return label + " · " + age
}

// timeIn is timeIn(at, now, zone): its layout turns from "15:04" to a
// dated one when the local day changes, so it reports the next midnight.
func (c *frameClock) timeIn(at, now uint64, zone *time.Location) string {
	local := time.UnixMilli(int64(now)).In(zone)
	midnight := time.Date(local.Year(), local.Month(), local.Day()+1, 0, 0, 0, 0, zone)
	c.changesAt(uint64(midnight.UnixMilli()))
	return timeIn(at, now, zone)
}

// limitAge is limitAge(now - observed), reporting its next step.
func (c *frameClock) limitAge(now, observed uint64) string {
	elapsed := satSub64(now, observed)
	unit := uint64(minuteMS)
	switch {
	case elapsed >= dayMS:
		unit = dayMS
	case elapsed >= limitHourMS:
		unit = limitHourMS
	}
	c.since(now, observed, unit)
	return limitAge(elapsed)
}

// limitReset is limitReset(at - now), reporting when the countdown steps.
func (c *frameClock) limitReset(now, at uint64) string {
	remaining := satSub64(at, now)
	unit := uint64(minuteMS)
	if remaining >= dayMS {
		unit = limitHourMS
	}
	c.until(now, at, unit)
	return limitReset(remaining)
}

// spins: a motion glyph (feedbackGlyph) is shown; it turns each spinner tick.
func (c *frameClock) spins(now uint64) {
	c.since(now, 0, uint64(spinnerTick.Milliseconds()))
}
