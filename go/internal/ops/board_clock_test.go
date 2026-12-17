package ops

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// oracleClockMS is the frozen clock the oracle scenes were recorded at.
const oracleClockMS = 1_791_600_000_000

// clockHorizonMS bounds the probe for a frame that reports no deadline: a
// day later, every relative time the board writes would have moved.
const clockHorizonMS = 24 * 60 * 60 * 1000

func frameText(b *tui.Buffer) []string {
	rows := make([]string, b.Area.Height)
	for y := range b.Area.Height {
		var line strings.Builder
		for x := range b.Area.Width {
			cell := b.At(x, y)
			fmt.Fprintf(&line, "%s", cell.Symbol)
		}
		rows[y] = line.String()
	}
	return rows
}

// A frame reports the moment its first clock-derived text changes: in
// every oracle scene, the frame painted just before that moment is the
// frame painted now. A formatter that writes from the clock without
// reporting its change fails here (#7784).
func TestEveryOracleFrameHoldsUntilItsClockDeadline(t *testing.T) {
	t.Cleanup(func() { frozenNowMS = 0 })
	// Keep the reference cells intact while each later probe is repainted.
	var reference, probeCanvas sceneCanvas
	for _, scene := range oracleScenes {
		for _, look := range boardLooks()[:1] {
			for _, size := range oracleSizes(t, scene, look.name) {
				paint := func(canvas *sceneCanvas, at uint64) (*tui.Buffer, frameClock) {
					frozenNowMS = oracleClockMS
					app := sceneCaseAt(t, scene, look.look, size)
					frozenNowMS, app.nowMS = at, at
					buffer := canvas.blank(size)
					app.renderFrame(buffer)
					return buffer, app.clock
				}
				first, clock := paint(&reference, oracleClockMS)
				// Probe just before the deadline and at a second, a minute,
				// an hour and a day: wherever the deadline is not reached and
				// every mark reads as painted, the frame must not change.
				edge := clock.deadline - 1
				if clock.deadline == clockNever {
					edge = 0
				}
				for _, probe := range []uint64{edge, oracleClockMS + 1000, oracleClockMS + 61_000, oracleClockMS + 3_601_000, oracleClockMS + clockHorizonMS} {
					if probe <= oracleClockMS || probe >= clock.deadline || clock.due(probe) {
						continue
					}
					later, _ := paint(&probeCanvas, probe)
					if slices.Equal(first.Content, later.Content) {
						continue
					}
					before, after := frameText(first), frameText(later)
					for row := range before {
						if before[row] != after[row] || row == len(before)-1 {
							t.Errorf("%s %dx%d: frame changed before its deadline (+%d ms)\n  now:   %q\n  later: %q", scene, size[0], size[1], probe-oracleClockMS, before[row], after[row])
							break
						}
					}
					break
				}
			}
		}
	}
}

// exactChange checks that a reported deadline is the first moment text
// differs from what it reads now: the same just before, different at it.
func exactChange(t *testing.T, name string, now uint64, report func(c *frameClock, now uint64), text func(now uint64) string) {
	t.Helper()
	var c frameClock
	c.begin()
	report(&c, now)
	if c.deadline == clockNever {
		// Reporting nothing is right only for text that never moves.
		if later := text(now + 30*86_400_000); later != text(now) {
			t.Fatalf("%s at %d reported nothing, but reads %q then %q", name, now, text(now), later)
		}
		return
	}
	if text(c.deadline-1) != text(now) || text(c.deadline) == text(now) {
		t.Fatalf("%s at %d: deadline %d (+%d ms): %q, before %q, at %q", name, now, c.deadline, c.deadline-now, text(now), text(c.deadline-1), text(c.deadline))
	}
}

// Each clock formatter reports the exact moment its text steps.
func TestClockFormattersReportTheirNextStep(t *testing.T) {
	zone := time.FixedZone("UTC+8", 8*3600)
	base := uint64(oracleClockMS)
	for _, elapsed := range []uint64{0, 1, 999, 1000, 59_999, 60_000, 61_234, 3_599_999, 3_600_000, 86_399_999, 86_400_000, 3*86_400_000 + 17} {
		at := base - elapsed
		exactChange(t, "age", base, func(c *frameClock, now uint64) { c.age(now, at) }, func(now uint64) string { return requestAge(now, at) })
		exactChange(t, "limitAge", base, func(c *frameClock, now uint64) { c.limitAge(now, at) }, func(now uint64) string { return limitAge(satSub64(now, at)) })
	}
	for _, left := range []uint64{1, 59_999, 60_000, 60_001, 3_600_000, 86_400_000, 86_400_001, 5*86_400_000 + 3_600_123} {
		at := base + left
		exactChange(t, "limitReset", base, func(c *frameClock, now uint64) { c.limitReset(now, at) }, func(now uint64) string { return limitReset(satSub64(at, now)) })
		exactChange(t, "terminal minutes", base, func(c *frameClock, now uint64) { c.untilCeil(now, at, 60_000) }, func(now uint64) string {
			return fmt.Sprint(terminalMinutesLeft(terminalSend{expiresAtMS: at}, now))
		})
	}
	for _, at := range []uint64{base - 5*3_600_000, base - 40*86_400_000, base - 400*86_400_000} {
		exactChange(t, "timeIn", base, func(c *frameClock, now uint64) { c.timeIn(at, now, zone) }, func(now uint64) string {
			// The layout changes at the local day; the text then too.
			return timeIn(at, now, zone) + fmt.Sprint(time.UnixMilli(int64(now)).In(zone).YearDay())
		})
	}
	exactChange(t, "spinner", base+17, func(c *frameClock, now uint64) { c.spins(now) }, func(now uint64) string { return feedbackGlyph(now, true) })
}

// A frame with nothing derived from the clock never ticks dirty; a mark
// ticks dirty exactly when its text reads differently.
func TestAStaticFrameNeverTicksAndMarksTickOnChange(t *testing.T) {
	var c frameClock
	c.begin()
	if c.due(oracleClockMS + 365*86_400_000) {
		t.Fatal("a frame with no clock text ticked dirty")
	}
	c.mark(oracleClockMS, func(now uint64) string { return fmt.Sprint(now / 10_000) })
	if c.due(oracleClockMS+9_999) || !c.due(oracleClockMS+10_000) {
		t.Fatal("the mark did not tick exactly when its text changed")
	}
	c.begin()
	if len(c.marks) != 0 || c.due(oracleClockMS+10_000) {
		t.Fatal("a new frame kept the last frame's marks")
	}
}

// A mark's text may run formatters that report (a usage reading marks its
// own trend): reading it, when painted or on a tick, adds no marks and
// moves no deadline, so ticks never grow the frame's marks.
func TestReadingAMarkReportsNothing(t *testing.T) {
	var c frameClock
	c.begin()
	text := func(now uint64) string {
		c.mark(now, func(uint64) string { return "nested" })
		c.changesAt(now + 1)
		return fmt.Sprint(now / 60_000)
	}
	c.mark(oracleClockMS, text)
	for tick := range uint64(5) {
		c.due(oracleClockMS + tick*1000)
	}
	if len(c.marks) != 1 || c.deadline != clockNever {
		t.Fatalf("marks %d, deadline %d after reading", len(c.marks), c.deadline)
	}
}
