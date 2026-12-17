package ops

import (
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
	"github.com/tmt-ninja/tmt/go/internal/vt100"
)

// The board's pointer (board/app.rs mouse): presses land on what the last
// paint recorded, never on geometry the frame no longer shows.

// doubleClickMS is app.rs DOUBLE_CLICK.
const doubleClickMS = 400

// panelSurface is the panel terminal's screen as painted: its rows'
// symbols, trailing blanks cut (conversation/source.rs snapshot).
type panelSurface struct {
	id   string
	area tui.Rect
	text string
}

// panelSelection is a drag over a painted panelSurface (the conversation
// source cell selection): the selected bytes of the surface's text.
type panelSelection struct {
	surface  panelSurface
	text     tui.Editor
	dragging bool
}

// snapshotSurface reads the painted cells of area as text.
func snapshotSurface(buffer *tui.Buffer, id string, area tui.Rect) panelSurface {
	rows := make([]string, 0, area.Height)
	for y := area.Y; y < area.Bottom(); y++ {
		var line strings.Builder
		for x := area.X; x < area.Right(); {
			symbol := buffer.At(x, y).Symbol
			line.WriteString(symbol)
			x += uint16(max(clistyle.DisplayWidth(symbol), 1))
		}
		rows = append(rows, strings.TrimRight(line.String(), " "))
	}
	return panelSurface{id: id, area: area, text: strings.Join(rows, "\n")}
}

func left(event tui.MouseEvent, kind tui.MouseEventKind) bool {
	return event.Kind == kind && event.Button == tui.MouseLeft
}

// BoardHover identifies what a pointer highlights across a batch of moves.
// Compare targets by value, since paint rebuilds the hit rectangles.
type BoardHover struct {
	Message                                        string
	held                                           OpsTarget
	link                                           notesLinkRef
	hasLink                                        bool
	route                                          flowRoute
	toolbar, composer, command, standalone, inline tui.Rect
	divider                                        string
}

func (b *BoardSession) HoverTarget() BoardHover {
	a := b.app
	h := BoardHover{route: a.flow.heat.hovered, toolbar: a.toolbarHover, composer: a.composerHover, divider: a.resize.hover}
	if a.menu != nil {
		h.command = a.menu.hovered
	}
	if a.standalone.hovered != nil {
		h.standalone = *a.standalone.hovered
	}
	if a.links.hovered != nil {
		h.inline = a.links.hovered.area
	}
	if a.kept.hover != nil {
		h.Message = *a.kept.hover
	}
	if a.digest.hover != nil {
		h.held = *a.digest.hover
	}
	if c := a.notesOverlay; c != nil && c.hovered != nil {
		h.link, h.hasLink = *c.hovered, true
	}
	return h
}

// mouse is one pointer event on the board.
func (a *boardApp) mouse(event tui.MouseEvent) {
	if a.resizeMouse(event, time.Now()) {
		return
	}
	if left(event, tui.MouseDown) && !a.modalOpen() && !a.searching && a.input == nil {
		if a.chart != nil && !a.flow.open && a.tab == TabAgents {
			for id, r := range a.chart.controlHits {
				if !r.Contains(tui.Position{X: event.Column, Y: event.Row}) {
					continue
				}
				if id == "each" {
					a.openChartEach(r)
				} else {
					a.openLiveWindow(r)
				}
				return
			}
		}
		for _, area := range a.leaderboard.window {
			if area.Contains(tui.Position{X: event.Column, Y: event.Row}) {
				a.openLiveWindow(area)
				return
			}
		}
	}
	if a.flow.open {
		if a.overlayMouse(event) || a.leaderboard.mouse(event) {
			return
		}
		if left(event, tui.MouseDown) {
			at := tui.Position{X: event.Column, Y: event.Row}
			if a.flow.viewHit.Contains(at) {
				a.openFlowView()
				return
			}
			for i, r := range a.flow.rotate {
				if r.Contains(at) {
					a.flow.turn(2*i - 1)
					return
				}
			}
			for _, hit := range a.tabHits {
				if hit.area.Contains(tui.Position{X: event.Column, Y: event.Row}) && hit.tab < 2 {
					a.flow.open = false
					a.selectTab(OpsTab(hit.tab))
					return
				}
			}
		}
		a.flowMouse(event)
		return
	}
	if event.Kind == tui.MouseMoved {
		at := tui.Position{X: event.Column, Y: event.Row}
		a.links.hovered = nil
		a.standalone.hovered = nil
		a.composerHover = tui.Rect{}
		a.toolbarHover = tui.Rect{}
		if !a.modalOpen() {
			if a.searchHit.Contains(at) {
				a.toolbarHover = a.searchHit
			}
			if a.chart != nil {
				for _, r := range a.chart.controlHits {
					if r.Contains(at) {
						a.toolbarHover = r
						break
					}
				}
			}
			for _, hit := range a.workspaceActions {
				if hit.kind == hitMemberNotes && hit.area.Contains(at) {
					a.composerHover = hit.area
					break
				}
			}
			for _, rect := range []tui.Rect{a.composerActions.keep, a.composerActions.checklist} {
				if rect.Contains(at) {
					a.composerHover = rect
					break
				}
			}
		}
		if a.menu != nil && a.menu.title == "Command" {
			a.menuMouse(event)
			return
		}
		if a.standalone.shown && a.menu == nil && a.confirm == nil {
			for _, button := range a.standalone.hits.Buttons {
				if button != nil && button.Contains(at) {
					a.standalone.hovered = button
					break
				}
			}
		} else if !a.modalOpen() {
			for _, hit := range a.links.hits {
				if hit.area.Contains(at) {
					a.links.hovered = &hit
					break
				}
			}
		}
		a.hoverHeld(tui.Position{X: event.Column, Y: event.Row})
		if c := a.notesOverlay; c != nil && a.notesModal() {
			c.movePointer(event.Column, event.Row)
		}
		a.keptRepliesMouse(event)
		a.keepHover(event)
		return
	}
	// Only the visible lift owns the pointer.
	if a.notesModal() && a.tab == TabAgents {
		a.notesEvent(tui.Event{Kind: tui.EventMouse, Mouse: event})
		return
	}
	if a.moving != nil {
		return
	}
	// The jump button covers transcript links, selections and keep controls.
	if hit := a.conversation.jumpHit; hit != nil && !a.loading && !a.modalOpen() && left(event, tui.MouseDown) && hit.Contains(tui.Position{X: event.Column, Y: event.Row}) {
		a.scrollPane(PaneReplies, scrollStep{bottom: true})
		return
	}
	if a.keepClick(event) {
		return
	}
	if a.frameMouse(event) {
		return
	}
	if a.overlayMouse(event) {
		return
	}
	a.selectionOutsidePress(event)
	if hit := a.conversation.sendNowHit; hit != nil && !a.modalOpen() && left(event, tui.MouseDown) && hit.area.Contains(tui.Position{X: event.Column, Y: event.Row}) {
		a.pressSendNow()
		return
	}
	if !a.modalOpen() && a.leaderboard.mouse(event) {
		return
	}
	if a.providerAnswerMouse(event) {
		return
	}
	if a.roomChecklistMouse(event) || a.workspaceActionMouse(event) || a.orchMouse(event) {
		return
	}
	if a.cronMouse(event) || a.digestMouse(event) {
		return
	}
	if event.Kind == tui.MouseScrollUp || event.Kind == tui.MouseScrollDown {
		a.kept.hover = nil
		if !a.modalOpen() {
			lines := 3
			if event.Kind == tui.MouseScrollUp {
				lines = -lines
			}
			for pane, drawn := range a.scrollFrame.drawn {
				if drawn.area.Contains(tui.Position{X: event.Column, Y: event.Row}) && !a.collapsedPanes()[pane] {
					a.scrollPane(pane, scrollStep{lines: lines})
					if pane == PaneRows {
						a.follow = false
					}
					break
				}
			}
		}
		return
	}
	if a.panelMouse(event) {
		return
	}
	if !a.modalOpen() && a.selectionMenuMouse(event) {
		return
	}
	if a.pasteChipMouse(event) {
		return
	}
	if a.memberLinkMouse(event) {
		return
	}
	// A press outside the open message keeps its draft, closes it and gives
	// the keys back to the list (app.rs mouse), so choosing another agent
	// never leaves the first one's composer taking the keys (#7776).
	if left(event, tui.MouseDown) && a.input != nil && a.input.compose == composeTalk && a.input.draftKey != nil &&
		(a.inputBand == nil || !a.inputBand.Contains(tui.Position{X: event.Column, Y: event.Row})) {
		a.rememberDraft()
		a.input = nil
		a.updateMentions()
		a.focus = 0
	}
	if left(event, tui.MouseDown) && !a.modalOpen() && !a.loading && a.input == nil {
		at := tui.Position{X: event.Column, Y: event.Row}
		if a.searchClear.Contains(at) {
			a.searchEditor.Clear()
			a.searching = false
			a.applySearch()
			return
		}
		if a.searchHit.Contains(at) {
			if !a.searching {
				a.workspaceAction("Search")
			}
			return
		}
	}
	if !a.modalOpen() && a.selectionMouse(event, time.Now()) {
		return
	}
	if a.unreadCountMouse(event) || a.composerUnreadMouse(event) {
		return
	}
	if a.composerPress(event) {
		return
	}
	if !a.loading && a.keptRepliesMouse(event) {
		return
	}
	at := tui.Position{X: event.Column, Y: event.Row}
	if left(event, tui.MouseDown) {
		for _, hit := range a.tabHits {
			if hit.area.Contains(at) {
				a.focus = 0
				if hit.tab == 2 {
					a.flow.open = true
					return
				}
				a.workspaceAction([...]string{"Agents", "Activity"}[min(hit.tab, 1)])
				return
			}
		}
	}
	if event.Kind == tui.MouseDown && event.Button == tui.MouseRight {
		if a.openMessageActions(at) {
			return
		}
		a.openRowActionsAt(at)
		return
	}
	if !left(event, tui.MouseDown) {
		return
	}
	if a.webArea != nil && a.webArea.Contains(at) && a.stripEnabled() {
		a.workspaceAction("OpenWeb")
		return
	}
	// The driver chip opens the Terminal keys menu and reads the keys again.
	if area := a.driverChipArea; area != nil && area.Contains(at) && a.driverKeys != nil {
		a.openDriverKeys(*area)
		a.readDriverKeys()
		return
	}
	if !a.loading {
		for _, hit := range a.hits {
			if hit.kind == hitQuota && hit.area.Contains(at) {
				a.openQuotaDetails()
				return
			}
		}
	}
	// The hovered squad's idle-alert cell opens its editor.
	if a.idleAlertHover != nil && a.idleHoverArea != nil && a.idleHoverArea.Contains(at) {
		room := *a.idleAlertHover
		a.openIdleAlert(&room)
		return
	}
	for _, hit := range a.hits {
		if hit.kind != hitRow || !hit.area.Contains(at) {
			continue
		}
		// A click on a row puts focus on the list first (focus_at), so the
		// chat's composer stops taking keys once another agent is chosen.
		a.focus = 0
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
		if text, ok := a.terminal.selectedText(); ok && event.Kind == tui.MouseUp {
			a.copyJob(text, copySelection)
		}
	}
	return true
}

// overlayMouse: a shown dialog takes every press.
func (a *boardApp) overlayMouse(event tui.MouseEvent) bool {
	if a.rowTool != nil {
		a.rowDialogEvent(tui.Event{Kind: tui.EventMouse, Mouse: event})
		return true
	}
	if a.memberSession != nil {
		a.memberSessionEvent(tui.Event{Kind: tui.EventMouse, Mouse: event})
		return true
	}
	if menu := a.menu; menu != nil {
		var outer *tui.Rect
		if menu.surface != nil && menu.surface.state != nil {
			outer = menu.surface.state.outer()
		}
		// An outside press closes the menu and lands beneath it.
		if left(event, tui.MouseDown) && (outer == nil || !outer.Contains(tui.Position{X: event.Column, Y: event.Row})) {
			a.menu = nil
		} else {
			a.menuMouse(event)
			return true
		}
	}
	if a.namePrompt != nil {
		a.nameEvent(tui.Event{Kind: tui.EventMouse, Mouse: event})
		return true
	}
	if a.confirm != nil {
		a.confirmEvent(nil, &event)
		return true
	}
	if s := &a.standalone; s.shown && s.page != nil {
		// An outside press closes the page and lands beneath it.
		if left(event, tui.MouseDown) && !s.hits.Outer.Contains(tui.Position{X: event.Column, Y: event.Row}) {
			a.standaloneTaskDo(s.close())
			a.syncTalkRunCard()
		} else {
			a.standaloneEvent(tui.Event{Kind: tui.EventMouse, Mouse: event})
			return true
		}
	}
	if a.planFormShown() && a.confirm == nil {
		a.activityPlanEvent(tui.Event{Kind: tui.EventMouse, Mouse: event})
		return true
	}
	if message := a.orch.jobText; message != nil {
		if left(event, tui.MouseDown) && !message.outer.Contains(tui.Position{X: event.Column, Y: event.Row}) {
			a.orch.jobText = nil
		} else {
			message.scroll.Input(tui.Event{Kind: tui.EventMouse, Mouse: event})
		}
		return true
	}
	if a.orch.why != nil {
		// An outside press closes the dialog and is taken.
		at := tui.Position{X: event.Column, Y: event.Row}
		if outer := a.orch.why.view.outer(); left(event, tui.MouseDown) && (outer == nil || !outer.Contains(at)) {
			a.orch.why = nil
		} else {
			a.orchWhyEvent(tui.Event{Kind: tui.EventMouse, Mouse: event})
		}
		return true
	}
	if a.roomChecklistShown() {
		// An outside press closes the sheet and is taken.
		at := tui.Position{X: event.Column, Y: event.Row}
		if outer := a.roomChecklist.modalOuter(); left(event, tui.MouseDown) && (outer == nil || !outer.Contains(at)) {
			a.roomChecklistClose()
		} else {
			a.roomChecklistEvent(tui.Event{Kind: tui.EventMouse, Mouse: event})
		}
		return true
	}
	if a.notesModal() {
		// An outside press closes the sheet and is taken.
		at := tui.Position{X: event.Column, Y: event.Row}
		if outer := a.notesOverlay.modalOuter(); left(event, tui.MouseDown) && (outer == nil || !outer.Contains(at)) {
			a.closeNotesPage()
		} else {
			a.notesEvent(tui.Event{Kind: tui.EventMouse, Mouse: event})
		}
		return true
	}
	if s := &a.providerAnswer; s.shown() {
		// An outside press closes the dialog and lands beneath it.
		if left(event, tui.MouseDown) && !s.hits.Outer.Contains(tui.Position{X: event.Column, Y: event.Row}) {
			s.close()
		} else {
			a.providerAnswerEvent(tui.Event{Kind: tui.EventMouse, Mouse: event})
			return true
		}
	}
	if f := a.terminalKeys; f != nil {
		// A dialog closes on an outside press and takes it.
		if left(event, tui.MouseDown) && !f.hits.Outer.Contains(tui.Position{X: event.Column, Y: event.Row}) {
			a.hideTerminalKeys()
			return true
		}
		a.terminalKeysEvent(tui.Event{Kind: tui.EventMouse, Mouse: event})
		return true
	}
	if a.form != nil && a.form.shown && a.form.close != nil {
		a.closeMemberEvent(nil, &event)
		return true
	}
	if o := a.unreadOverlay; o != nil && a.help == nil {
		// An outside press closes Unread and takes it.
		if left(event, tui.MouseDown) && (o.outer == nil || !o.outer.Contains(tui.Position{X: event.Column, Y: event.Row})) {
			a.closeUnread()
			return true
		}
		a.unreadOverlayEvent(tui.Event{Kind: tui.EventMouse, Mouse: event})
		return true
	}
	if c := a.recovery; c != nil && c.active {
		// A dialog closes on an outside press and takes it.
		state := c.panel
		switch c.screen {
		case recoveryList:
			state = c.list
		case recoverySave:
			state = c.form
		}
		if outer := state.outer(); left(event, tui.MouseDown) && (outer == nil || !outer.Contains(tui.Position{X: event.Column, Y: event.Row})) {
			c.close()
			return true
		}
		a.recoveryEvent(tui.Event{Kind: tui.EventMouse, Mouse: event})
		return true
	}
	if a.quotaDetails != nil {
		return a.quotaDetailsMouse(event)
	}
	if a.panels != nil {
		a.panelsEvent(tui.Event{Kind: tui.EventMouse, Mouse: event})
		return true
	}
	if p := a.themePicker; p != nil {
		// A dialog closes on an outside press and takes it.
		if outer := p.ui.outer(); left(event, tui.MouseDown) && outer != nil && !outer.Contains(tui.Position{X: event.Column, Y: event.Row}) {
			a.look, a.themePicker = p.opening, nil
			return true
		}
		a.themePickerEvent(tui.Event{Kind: tui.EventMouse, Mouse: event})
		return true
	}
	if o := a.settings; o != nil {
		state := o.ui
		if o.editing != nil && o.prompt != nil {
			state = o.prompt
		}
		// A dialog closes on an outside press and takes it.
		if outer := state.outer(); left(event, tui.MouseDown) && outer != nil && !outer.Contains(tui.Position{X: event.Column, Y: event.Row}) {
			a.settings, a.refreshWanted = nil, true
			return true
		}
		a.settingsEvent(tui.Event{Kind: tui.EventMouse, Mouse: event})
		return true
	}
	if a.newMember != nil && a.newMember.shown {
		if a.outsideInput(event) {
			a.newMemberClose()
			return true
		}
		a.newMemberMouse(event)
		return true
	}
	if a.idleEditor != nil && a.idleEditor.shown {
		a.idleAlertMouse(event)
		return true
	}
	if a.switchTool != nil && a.switchTool.shown {
		if a.outsideInput(event) {
			a.switchToolClose()
		} else {
			a.switchToolMouse(event)
		}
		return true
	}
	if a.form != nil && a.form.shown {
		if a.outsideInput(event) {
			a.workspaceClose()
			a.input = nil
		} else {
			a.workspaceFormMouse(event)
		}
		return true
	}
	if a.offline.dialog != nil && a.offline.dialog.shown {
		return true
	}
	if a.help != nil {
		a.helpEvent(tui.Event{Kind: tui.EventMouse, Mouse: event})
		return true
	}
	return false
}

// composerPress: a press on the painted composer focuses it, opening the
// selected conversation's draft, and puts the caret under the pointer
// (app.rs mouse, #7786).
func (a *boardApp) composerPress(event tui.MouseEvent) bool {
	at := tui.Position{X: event.Column, Y: event.Row}
	if !left(event, tui.MouseDown) || a.modalOpen() || a.inputBand == nil || !a.inputBand.Contains(at) {
		return false
	}
	hits := a.composerActions
	if hits.keep.Contains(at) || hits.checklist.Contains(at) {
		projection := a.composerProjection()
		if projection == nil || !sameDraftKey(projection.key, hits.draft) {
			return true
		}
		if hits.checklist.Contains(at) {
			if key := a.conversationChecklistKey(); key != nil && hits.notes != nil && *key == *hits.notes && a.ctrlLIsChecklist() {
				a.openNotesFromInput()
			}
		} else if hits.draft != nil && a.keepReplyCapable() {
			if a.input == nil {
				a.focusComposer()
			}
			if a.input != nil && sameDraftKey(a.input.draftKey, hits.draft) {
				a.toggleKeepReply()
			}
		}
		return true
	}
	if a.input == nil {
		if a.composerProjection() == nil {
			return false
		}
		a.focusComposer()
	}
	input := a.input
	if input == nil || input.compose != composeTalk || input.draftKey == nil {
		return false
	}
	if area := a.inputViewport; area != nil && area.Contains(at) {
		skip := input.text.Layout(area.Width).Reveal(0, area.Height)
		input.text.Place(area.Width, skip+int(at.Y-area.Y), int(at.X-area.X), false)
	}
	return true
}

func (a *boardApp) outsideInput(event tui.MouseEvent) bool {
	return left(event, tui.MouseDown) && a.inputBand != nil && !a.inputBand.Contains(tui.Position{X: event.Column, Y: event.Row})
}

// panelMouse: a press on the selected terminal's screen types into it and
// starts a cell selection; a drag extends it; the release copies it.
func (a *boardApp) panelMouse(event tui.MouseEvent) bool {
	at := tui.Position{X: event.Column, Y: event.Row}
	surface := a.terminals.surface
	place := func(selection *panelSelection, selecting bool) {
		area := selection.surface.area
		column := min(max(event.Column, area.X), area.Right()) - area.X
		row := min(max(event.Row, area.Y), area.Bottom()-1) - area.Y
		selection.text.Place(area.Width, int(row), int(column), selecting)
	}
	// A selection lives only while its painted surface does, under its terminal.
	fresh := func(selection *panelSelection) bool {
		_, row := a.selectedTerminal()
		return surface != nil && *surface == selection.surface && row != nil && row.id == surface.id
	}
	switch {
	case left(event, tui.MouseDown):
		_, row := a.selectedTerminal()
		if row == nil || row.ended || surface == nil || surface.id != row.id || !surface.area.Contains(at) {
			a.terminals.selection = nil
			return false
		}
		a.terminalType()
		selection := &panelSelection{surface: *surface, text: tui.NewEditor(surface.text), dragging: true}
		place(selection, false)
		a.terminals.selection = selection
		return true
	case left(event, tui.MouseDrag), left(event, tui.MouseUp):
		selection := a.terminals.selection
		if selection == nil {
			return false
		}
		if !fresh(selection) {
			a.terminals.selection = nil
			return true
		}
		if !selection.dragging {
			return true
		}
		place(selection, true)
		if event.Kind == tui.MouseUp {
			selection.dragging = false
			if picked := selection.text.Selection(); picked.Start < picked.End {
				a.copyJob(selection.text.String()[picked.Start:picked.End], copySelection)
			}
		}
		return true
	}
	return false
}

// paintPanelSelection highlights the selected cells over the surface just
// painted, only while every selected cell still shows the selected text.
func (a *boardApp) paintPanelSelection(buffer *tui.Buffer, surface panelSurface) {
	selection := a.terminals.selection
	if selection == nil || selection.surface != surface {
		return
	}
	picked := selection.text.Selection()
	if picked.Start >= picked.End {
		return
	}
	area := surface.area
	layout := selection.text.Layout(area.Width)
	type cell struct{ x, y, width uint16 }
	var highlights []cell
	for row, line := range *layout.Lines {
		if row >= int(area.Height) {
			break
		}
		for _, each := range line.Cells {
			if each.Source.Start >= picked.End || each.Source.End <= picked.Start {
				continue
			}
			x, y := area.X+uint16(each.Column), area.Y+uint16(row)
			if x >= area.Right() || buffer.At(x, y).Symbol != each.Text {
				return
			}
			highlights = append(highlights, cell{x, y, uint16(each.Width)})
		}
	}
	style := a.look.selection()
	for _, each := range highlights {
		for x := each.x; x < min(each.x+each.width, area.Right()); x++ {
			buffer.At(x, each.y).SetStyle(style)
		}
	}
}
