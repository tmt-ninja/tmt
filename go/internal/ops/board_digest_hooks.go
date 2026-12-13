package ops

import (
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func (a *boardApp) digestKey(key tui.KeyEvent) bool {
	if a.digest.held != nil {
		a.heldKey(key)
		return true
	}
	if a.digest.menu != nil {
		a.digestMenuEvent(tui.Event{Kind: tui.EventKey, Key: key})
		return true
	}
	if a.tab != TabAgents || a.modalOpen() || a.input != nil || a.searching {
		return false
	}
	name, ok := eventName(key)
	if !ok {
		return false
	}
	action := a.bindings()[name]
	if action == nil && name == "h" && a.focused() == PaneRows && a.workspace.Selected != nil {
		for _, cell := range a.digest.cells {
			if cell.target == *a.workspace.Selected {
				a.openHeld(cell)
				return true
			}
		}
	}
	if action == nil {
		return false
	}
	if action.Verb == "digest" {
		a.openDigest(a.workspace.Selected)
		return true
	}
	return false
}

func (a *boardApp) digestMouse(event tui.MouseEvent) bool {
	if a.digest.held != nil {
		a.heldMouse(event)
		return true
	}
	if a.tab == TabAgents && !a.modalOpen() && a.input == nil && !a.searching && left(event, tui.MouseDown) {
		for _, cell := range a.digest.cells {
			if cell.area.Contains(tui.Position{X: event.Column, Y: event.Row}) {
				a.openHeld(cell)
				return true
			}
		}
	}
	if a.digest.menu == nil {
		return false
	}
	a.digestMenuEvent(tui.Event{Kind: tui.EventMouse, Mouse: event})
	return true
}

func (a *boardApp) digestPaste(text string) bool {
	if a.digest.held != nil {
		return true
	}
	if a.digest.menu == nil {
		return false
	}
	a.digestMenuEvent(tui.Event{Kind: tui.EventPaste, Paste: text})
	return true
}

func (a *boardApp) paintDigestOver(buffer *tui.Buffer) {
	// Only geometry from this frame can receive the next click.
	a.digest.cells, a.digest.painting = a.digest.painting, a.digest.cells[:0]
	if a.digest.held != nil {
		_, _, body, _ := workspaceBands(buffer.Area)
		a.paintHeld(buffer, body)
		return
	}
	m := a.digest.menu
	if m == nil {
		return
	}
	_, _, body, _ := workspaceBands(buffer.Area)
	if m.custom == nil {
		menu := &m.choices
		menu.surface.render(menu.entries, menu.selected, buffer, a.look, body)
		return
	}
	areas := m.dialog.Areas(body, [2]uint16{min(body.Width, 60), min(body.Height, 7)}, true)
	m.hits = m.dialog.Paint(areas, &m.state, buffer, tui.DialogLook{Theme: a.look.Theme, Depth: a.look.Depth, Active: true})
	field := areas.Content
	if field.IsEmpty() {
		return
	}
	m.hits.Fields = []tui.Rect{field}
	layout := m.custom.Layout(field.Width)
	cursor := layout.Paint(buffer, field, layout.Reveal(0, field.Height), m.custom.Selection(), a.look.role(clistyle.RoleText), a.look.selection())
	if m.state.Focus.Kind == tui.FocusField && cursor != nil {
		buffer.SetStyle(tui.NewRect(cursor.X, cursor.Y, 1, 1), a.look.selection())
	}
}

// digestHints are the Activity tab's keys for the footer.
func (a *boardApp) digestHints(width int) []keyHint { return nil }

// activitySummaryChart is the summary band's height when it draws the
// chart (digest_dashboard/summary.rs CHART_BAND).
const activitySummaryChart = 8

// activityBands splits area into the summary band, the budgets strip and
// the rest (digest_dashboard.rs activity_bands). The budgets strip joins
// with tui-codex's allowance painter; until then it takes no rows.
func (a *boardApp) activityBands(area tui.Rect) [3]tui.Rect {
	band := min(uint16(3), area.Height)
	if area.Height >= 18 {
		band = activitySummaryChart
	}
	return [3]tui.Rect{tui.NewRect(area.X, area.Y, area.Width, band), tui.NewRect(area.X, area.Y+band, area.Width, 0),
		tui.NewRect(area.X, area.Y+band, area.Width, area.Height-band)}
}

// activityCharted is whether a summary band this tall draws the chart.
func activityCharted(band tui.Rect) bool { return band.Height >= activitySummaryChart }

// paintActivitySummary paints the summary band and budgets
// (digest_dashboard.rs paint_activity_summary).
func (a *boardApp) paintActivitySummary(buffer *tui.Buffer, layout activityLayout) {}

// paintActivityAgents paints Agents by TOK (digest_dashboard.rs).
func (a *boardApp) paintActivityAgents(buffer *tui.Buffer, area tui.Rect) {}
