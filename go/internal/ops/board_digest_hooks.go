package ops

import (
	"fmt"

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
	if a.tab != TabAgents && !(a.tab == TabActivity && a.orch.section == sectionAgents) || a.modalOpen() || a.input != nil || a.searching {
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
		if a.tab == TabActivity {
			a.dispatchCommand("base")
			return true
		}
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
	if !a.modalOpen() && a.input == nil && !a.searching && left(event, tui.MouseDown) {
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
		body := a.workspaceBody(buffer.Area)
		a.paintHeld(buffer, body)
		return
	}
	m := a.digest.menu
	if m == nil {
		return
	}
	body := a.workspaceBody(buffer.Area)
	if m.custom == nil {
		menu := &m.choices
		menu.surface.render(menu.entries, menu.selected, buffer, a.look, body)
		return
	}
	areas := m.dialog.Areas(body, [2]uint16{min(body.Width, 60), min(body.Height, 7)}, true)
	m.hits = m.dialog.Paint(areas, &m.state, buffer, tui.DialogLook{Theme: a.look.Theme, Depth: a.look.Depth, Active: true, Hovered: &a.pointerCue})
	a.frameDialogCard(buffer, areas, false)
	field := areas.Content
	if field.Height > 1 {
		tui.PaintLeft(buffer, takeTop(&field, 1), tui.StyledLine("Duration · 20s, 10m or 1h", a.look.role(clistyle.RoleMuted)))
	}
	hint, role := "Empty restores default", clistyle.RoleMuted
	if !m.dialog.Buttons[0].IsEnabled() {
		hint, role = fmt.Sprintf("Limit %d bytes · Edit to retry", digestCustomLimit), clistyle.RoleBlocked
	}
	tui.PaintLeft(buffer, areas.Status, tui.StyledLine(hint, a.look.role(role)))
	a.paintPromptField(buffer, field, m.custom, m.state.Focus, &m.hits)
}

// The chart needs two summary rows plus five bar rows. The optional
// allowance strip uses one additional row.
const activitySummaryChart = 7

// Keep ten rows available for the list and orchestration controls.
func (a *boardApp) activityBands(area tui.Rect) [3]tui.Rect {
	policy := a.digestPanels()
	band := uint16(2)
	if policy.Shown(DigestSubscriptions) {
		band++
	}
	if policy.Shown(DigestChart) && area.Height >= 18 {
		band += activitySummaryChart - 2
	}
	summary := takeTop(&area, band)
	budget := uint16(0)
	if s := a.snapshot(); s != nil && policy.Shown(DigestSubscriptions) && len(s.Budgets) > 0 {
		heading := uint16(0)
		if area.Width >= 151 {
			heading = 1
		}
		n := min(len(s.Budgets)+int(heading), int(satSub16(area.Height, 10)))
		if n > int(heading) {
			budget = uint16(n)
		}
	}
	strip := takeTop(&area, budget)
	return [3]tui.Rect{summary, strip, area}
}

func activityCharted(band tui.Rect) bool { return band.Height >= activitySummaryChart }
