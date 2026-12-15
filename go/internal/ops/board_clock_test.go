package ops

import (
	"fmt"
	"slices"
	"strings"
	"testing"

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
	held := 0
	defer func() { t.Logf("%d frames held by surfaces that do not report yet", held) }()
	for _, scene := range oracleScenes {
		for _, look := range boardLooks()[:1] {
			for _, size := range oracleSizes(t, scene, look.name) {
				paint := func(at uint64) (*tui.Buffer, frameClock) {
					frozenNowMS = oracleClockMS
					app := sceneCaseAt(t, scene, look.look, size)
					frozenNowMS, app.nowMS = at, at
					buffer := tui.EmptyBuffer(tui.NewRect(0, 0, size[0], size[1]))
					app.renderFrame(buffer)
					return buffer, app.clock
				}
				first, clock := paint(oracleClockMS)
				if clock.held {
					held++
					continue
				}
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
					later, _ := paint(probe)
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
