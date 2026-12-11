package ops

import (
	"math"

	"github.com/tmt-ninja/tmt/go/internal/tui"
	"github.com/tmt-ninja/tmt/go/internal/tuicomponents"
)

// Agents usage projections for the tree (agents_live.rs): each member's
// activity cells over the activity window and squad sums. The burn cue,
// row flashes and count-up ease are motion; they join with the run loop.

func (w ActivityWindow) tokenWindow() TokenWindow {
	return [...]TokenWindow{60_000, 300_000, 600_000, 3_600_000}[w]
}

func (a *boardApp) activityWindowPreference() ActivityWindow {
	if snapshot := a.snapshot(); snapshot != nil {
		return snapshot.Preferences.ActivityWindow
	}
	return ActivityWindow(3)
}

// memberActivityCells is the member's twelve activity cells from its best
// meter, or nil when no meter observes it.
func (a *boardApp) memberActivityCells(id string) []*float64 {
	if a.view == nil {
		return nil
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
		hour, evidence, ok := meter.observation(id, 3_600_000, a.nowMS)
		if !ok {
			continue
		}
		// Rank by (evidence, span, complete); an equal later meter keeps the first.
		if best != nil && compareUsage(evidence, hour, bestEvidence, bestReading) <= 0 {
			continue
		}
		bestEvidence, bestReading = evidence, hour
		best = meter.memberTrendWindow(id, a.nowMS, a.activityWindowPreference().tokenWindow(), 12)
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
func (a *boardApp) memberTokens(id string) string {
	reading, ok := a.overviewMemberUsage(id)
	return tokenLabel(reading, ok)
}

func (a *boardApp) squadTokens(squad *OpsSquad) (string, bool) {
	seen := map[string]bool{}
	total, partial, known := uint64(0), squad.Observation != ObservationComplete, false
	for _, id := range squad.Members {
		if seen[id] {
			continue
		}
		seen[id] = true
		reading, ok := a.overviewMemberUsage(id)
		partial = partial || !ok || reading.partial
		if ok {
			known, total = true, total+reading.tokens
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
