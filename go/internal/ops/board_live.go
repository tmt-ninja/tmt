package ops

import (
	"fmt"
	"math"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
	"github.com/tmt-ninja/tmt/go/internal/tuicomponents"
)

// Agents usage projections for the tree (agents_live.rs): each member's
// activity cells over the activity window and squad sums. The burn cue,
// row flashes and count-up ease use the board's frame clock.

func (w ActivityWindow) tokenWindow() TokenWindow {
	return TokenWindow(chartRange[w]) * 60_000
}

// memberActivityCells is the member's twelve activity cells from its best
// meter, or nil when no meter observes it.
func (a *boardApp) memberActivityCells(id string) []*float64 {
	if a.view == nil {
		return nil
	}
	if a.liveWindow() > liveHourMS {
		return a.retainedTrend(id, 12)
	}
	if m := a.history.meter; m != nil {
		if _, _, ok := m.observation(id, a.liveWindow(), a.nowMS); ok {
			return m.memberTrendWindow(id, a.nowMS, a.liveWindow(), 12)
		}
	}
	var best []*float64
	var bestEvidence uint64
	var bestReading rateReading
	for _, squad := range sortedKeys(a.view.homeRate) {
		rate := a.view.homeRate[squad]
		if _, ok := rate.input.resumes[id]; !ok || !rate.settings.Enabled {
			continue
		}
		meter := a.homeMeter(squad)
		if meter == nil {
			continue
		}
		reading, evidence, ok := meter.observation(id, a.liveWindow(), a.nowMS)
		if !ok {
			continue
		}
		// Rank by (evidence, span, complete); an equal later meter keeps the first.
		if best != nil && compareUsage(evidence, reading, bestEvidence, bestReading) <= 0 {
			continue
		}
		bestEvidence, bestReading = evidence, reading
		best = meter.memberTrendWindow(id, a.nowMS, a.liveWindow(), 12)
	}
	return best
}

// squadActivityCells sums a complete squad's members cell by cell.
func (a *boardApp) squadActivityCells(room string) []*float64 {
	cells := make([]*float64, 12)
	snapshot := a.snapshot()
	if snapshot == nil {
		return cells
	}
	for _, squad := range snapshot.Roster.Squads {
		if squad.RoomID != room {
			continue
		}
		if squad.Observation != ObservationComplete {
			return cells
		}
		seen := map[string]bool{}
		total := make([]*float64, 12)
		for i := range total {
			zero := 0.0
			total[i] = &zero
		}
		for _, id := range squad.Members {
			if seen[id] {
				continue
			}
			seen[id] = true
			values := a.memberActivityCells(id)
			for i := range total {
				if values == nil || values[i] == nil || total[i] == nil {
					total[i] = nil
				} else {
					*total[i] += *values[i]
				}
			}
		}
		if len(seen) == 0 {
			return cells
		}
		return total
	}
	return cells
}

// memberTokens is a member's TOK cell; squadTokens sums its members once.
func (a *boardApp) memberCounterKey(id string) string {
	return "agents:member:" + id + ":range:" + a.tokRange().Argument()
}

// memberTokens is a member's TOK cell from its live counter.
func (a *boardApp) memberTokens(id string, width uint16, reduced bool) string {
	reading, ok := a.overviewMemberUsage(id)
	if !ok || width == 0 {
		return tokenLabel(reading, ok)
	}
	field := a.counters.live(a.memberCounterKey(id), &reading, reduced, a.nowMS)
	digits := field.digits()
	if clistyle.DisplayWidth(digits) <= int(width) {
		field.nextVisible = true
	} else {
		field.settle(field.target)
		digits = field.digits()
	}
	return digits
}

func (a *boardApp) squadTokens(squad *OpsSquad, width uint16, reduced bool) (string, bool) {
	seen := map[string]bool{}
	total, partial, known := uint64(0), squad.Observation != ObservationComplete, false
	for _, id := range squad.Members {
		if seen[id] {
			continue
		}
		seen[id] = true
		reading, ok := a.overviewMemberUsage(id)
		partial = partial || !ok || reading.partial
		if !ok {
			continue
		}
		if width == 0 {
			known, total = true, total+reading.tokens
			continue
		}
		field := a.counters.live(a.memberCounterKey(id), &reading, reduced, a.nowMS)
		if value := field.shown(); value != nil {
			known, total = true, total+*value
			field.nextVisible = true
		}
	}
	if !known {
		return "", false
	}
	return map[bool]string{true: "~", false: ""}[partial] + sourceTokens(total), true
}

// paintActivityCells paints activity over the row stripe, keeping its
// background and NO_COLOR selection.
func paintActivityCells(buffer *tui.Buffer, cell tui.Rect, values []*float64, selected bool, look Look) bool {
	var cells []*uint64
	any := false
	for _, value := range values {
		if value == nil || math.IsInf(*value, 0) || math.IsNaN(*value) || *value < 0 {
			cells = append(cells, nil)
			continue
		}
		any = true
		n := uint64(0)
		if *value != 0 {
			n = max(uint64(math.Round(*value)), 1)
		}
		cells = append(cells, &n)
	}
	if !any || cell.IsEmpty() {
		return false
	}
	grid := tuicomponents.NewCellGrid(tuicomponents.Size{Width: cell.Width, Height: 1})
	tuicomponents.ActivityCells{}.Render(tuicomponents.ActivityCellsProps{Values: cells, Selected: selected},
		tuicomponents.Rect{Width: cell.Width, Height: 1}, &grid)
	row := buffer.At(cell.X, cell.Y)
	bg, reversed := row.Bg, row.Modifier&tui.ModifierReversed != 0
	tui.PaintCellGrid(&grid, cell, buffer, look.Theme, look.Depth)
	for x := cell.X; x < cell.Right(); x++ {
		target := buffer.At(x, cell.Y)
		target.Bg = bg
		if reversed {
			target.Modifier |= tui.ModifierReversed
		} else {
			target.Modifier &^= tui.ModifierReversed
		}
	}
	return true
}

// burnCue holds each member's recent-burn cue until its deadline (ms).
func (a *boardApp) observeBurn(observations map[string]*bool, now uint64) {
	for id, until := range a.burn {
		if _, ok := observations[id]; !ok || until <= now {
			delete(a.burn, id)
		}
	}
	if a.burn == nil {
		a.burn = map[string]uint64{}
	}
	for id, update := range observations {
		switch {
		case update == nil:
			delete(a.burn, id)
		case *update:
			a.burn[id] = now + burnCueMS
		}
	}
}

func (a *boardApp) burning(id string) bool {
	until, ok := a.burn[id]
	return ok && until > a.nowMS
}

// rowFlash is a row's brief tint when it starts waiting, blocks or gains unread.
type rowFlash struct {
	prior   *[3]uint64 // waiting, blocked, unread
	started *uint64
	shown   uint8
}

func (f *rowFlash) stage(now uint64) uint8 {
	if f.started == nil {
		return 0
	}
	switch elapsed := satSub64(now, *f.started); {
	case elapsed < 400:
		return 2
	case elapsed < 1_200:
		return 1
	}
	return 0
}

func boolU64(value bool) uint64 {
	if value {
		return 1
	}
	return 0
}

func (a *boardApp) rowFlashStage(key string, waiting, blocked bool, unread uint64, motion bool, now uint64) uint8 {
	if a.flashes == nil {
		a.flashes = map[string]*rowFlash{}
	}
	flash := a.flashes[key]
	if flash == nil {
		flash = &rowFlash{}
		a.flashes[key] = flash
	}
	next := [3]uint64{boolU64(waiting), boolU64(blocked), unread}
	if motion && flash.prior != nil && (flash.prior[0] == 0 && waiting || flash.prior[1] == 0 && blocked || unread > flash.prior[2]) {
		flash.started = ptr(now)
	}
	if !motion {
		flash.started = nil
	}
	flash.prior = &next
	flash.shown = flash.stage(now)
	return flash.shown
}

func targetKey(target OpsTarget) string {
	return fmt.Sprintf("%d|%v|%s|%s", target.Kind, target.HasRoom, target.Room, target.Identity)
}
