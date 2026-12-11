package ops

import (
	"github.com/tmt-ninja/tmt/go/internal/tui"
	"github.com/tmt-ninja/tmt/go/internal/vt100"
)

// The board's pointer (board/app.rs mouse): presses land on what the last
// paint recorded, never on geometry the frame no longer shows.

// doubleClickMS is app.rs DOUBLE_CLICK.
const doubleClickMS = 400

// panelSelection is a drag over a panel terminal's screen (the
// conversation source cell selection): reading-order cells [from, to).
type panelSelection struct {
	id       string
	area     tui.Rect
	from, to int
}

func (s panelSelection) cells() (int, int) { return min(s.from, s.to), max(s.from, s.to) }

func (s panelSelection) place(column, row uint16) int {
	column = min(max(column, s.area.X), s.area.Right()) - s.area.X
	row = min(max(row, s.area.Y), s.area.Bottom()-1) - s.area.Y
	return int(row)*int(s.area.Width) + int(column)
}

func left(event tui.MouseEvent, kind tui.MouseEventKind) bool {
	return event.Kind == kind && event.Button == tui.MouseLeft
}

// mouse is one pointer event on the board.
func (a *boardApp) mouse(event tui.MouseEvent) {
	if event.Kind == tui.MouseMoved {
		return
	}
	// Only the visible lift owns the pointer.
	if a.moving != nil {
		return
	}
	if a.frameMouse(event) {
		return
	}
	if a.overlayMouse(event) {
		return
	}
	if a.panelMouse(event) {
		return
	}
	at := tui.Position{X: event.Column, Y: event.Row}
	if left(event, tui.MouseDown) {
		for _, hit := range a.tabHits {
			if hit.area.Contains(at) {
				a.focus = 0
				a.workspaceAction([...]string{"Agents", "Activity"}[min(hit.tab, 1)])
				return
			}
		}
	}
	if !left(event, tui.MouseDown) {
		return
	}
	for _, hit := range a.hits {
		if hit.kind != hitRow || !hit.area.Contains(at) {
			continue
		}
		a.notice = nil
		a.workspaceSelect(hit.row)
		double := a.lastClick != nil && a.lastClick.row == hit.row && a.nowMS-a.lastClick.atMS <= doubleClickMS
		a.lastClick = nil
		if !double {
			a.lastClick = &lastClick{row: hit.row, atMS: a.nowMS}
		}
		name := "click"
		if double {
			name = "double-click"
		}
		if action := a.bindings()[name]; action != nil && action.UI != nil {
			a.workspaceAction(action.UI.action)
		}
		return
	}
}

type lastClick struct {
	row  int
	atMS uint64
}

// frameMouse: the framed member owns every press; a menu closes on any press.
func (a *boardApp) frameMouse(event tui.MouseEvent) bool {
	if !a.isFramed() {
		return false
	}
	at := tui.Position{X: event.Column, Y: event.Row}
	if left(event, tui.MouseDown) {
		for _, hit := range a.terminal.hits {
			if hit.area.Contains(at) {
				a.frameAct(hit.hit)
				return true
			}
		}
	}
	if event.Kind == tui.MouseDown && a.terminal.menu != nil {
		a.terminal.setMenu(nil)
		return true
	}
	area := a.terminal.area
	if _, dialog := a.frameDialog(); area == nil || !area.Contains(at) || dialog {
		return true
	}
	cell := [2]uint16{event.Column - area.X, event.Row - area.Y}
	if a.terminal.modes().Mouse != vt100.MouseOff {
		// The program takes the pointer; its bytes join with the stream reader.
		return true
	}
	switch {
	case left(event, tui.MouseDown):
		a.terminal.selection = &[2][2]uint16{cell, cell}
	case left(event, tui.MouseDrag), left(event, tui.MouseUp):
		if a.terminal.selection != nil {
			a.terminal.selection[1] = cell
		}
		// On release the selection is copied through the lane.
	}
	return true
}

// overlayMouse: a shown dialog takes every press.
func (a *boardApp) overlayMouse(event tui.MouseEvent) bool {
	if a.confirm != nil {
		a.confirmEvent(nil, &event)
		return true
	}
	return a.newMember != nil && a.newMember.shown || a.switchTool != nil && a.switchTool.shown ||
		a.offline.dialog != nil && a.offline.dialog.shown || a.form != nil && a.form.shown
}

// panelMouse: a press on the selected terminal's screen types into it and
// starts a cell selection; a drag or release extends that selection.
func (a *boardApp) panelMouse(event tui.MouseEvent) bool {
	at := tui.Position{X: event.Column, Y: event.Row}
	switch {
	case left(event, tui.MouseDown):
		_, row := a.selectedTerminal()
		panel := a.terminals.panel
		if row == nil || row.ended || panel == nil || panel.id != row.id || a.terminal.area == nil || !a.terminal.area.Contains(at) {
			a.terminals.selection = nil
			return false
		}
		a.terminalType()
		selection := panelSelection{id: row.id, area: *a.terminal.area}
		selection.from = selection.place(event.Column, event.Row)
		selection.to = selection.from
		a.terminals.selection = &selection
		return true
	case left(event, tui.MouseDrag), left(event, tui.MouseUp):
		selection := a.terminals.selection
		if selection == nil {
			return false
		}
		selection.to = selection.place(event.Column, event.Row)
		// On release the selection is copied through the lane.
		return true
	}
	return false
}

// paintPanelSelection highlights the selected cells over the screen just painted.
func (a *boardApp) paintPanelSelection(buffer *tui.Buffer, id string, area tui.Rect) {
	selection := a.terminals.selection
	if selection == nil || selection.id != id || selection.area != area {
		return
	}
	from, to := selection.cells()
	style := a.look.selection()
	for at := from; at < to; at++ {
		x, y := area.X+uint16(at%int(area.Width)), area.Y+uint16(at/int(area.Width))
		if y < area.Bottom() {
			buffer.At(x, y).SetStyle(style)
		}
	}
}
