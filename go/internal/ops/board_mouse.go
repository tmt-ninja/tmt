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
	Message                                             string
	held                                                OpsTarget
	link                                                notesLinkRef
	hasLink                                             bool
	route                                               flowRoute
	lamp                                                tui.Rect
	toolbar, composer, command, standalone, inline, cue tui.Rect
	divider                                             string
}

func (b *BoardSession) HoverTarget() BoardHover {
	a := b.app
	h := BoardHover{cue: a.pointerCue, route: a.flow.heat.hovered, toolbar: a.toolbarHover, composer: a.composerHover, divider: a.resize.hover}
	// Animated captions sample the latest pointer at the next pulse,
	// without rebuilding the globe on every cell crossed by the mouse.
	// Static scenes need an explicit hover frame.
	if len(a.pulse.echoes) == 0 || b.AnimationDelay() == 0 {
		h.lamp = a.flow.lamp
	}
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
	a.pointerCue = tui.Rect{}
	a.flow.lamp = tui.Rect{}
	if a.palette != nil {
		a.paletteMouse(event)
		return
	}
	if a.kept.picker != nil && !a.modalOpen() {
		a.keepPickerMouse(event)
		return
	}
	atPointer := tui.Position{X: event.Column, Y: event.Row}
	if !a.modalOpen() && !a.searching && a.input == nil && (left(event, tui.MouseDown) || event.Kind == tui.MouseMoved) {
		if a.leaderboard.rankings.Contains(atPointer) {
			if event.Kind == tui.MouseMoved {
				a.pointerCue = a.leaderboard.rankings
			} else {
				a.openRankings()
			}
			return
		}
		for _, hit := range a.activityHits {
			if hit.area.Contains(atPointer) {
				if event.Kind == tui.MouseMoved {
					a.pointerCue = hit.area
				} else {
					switch hit.tab {
					case 0:
						a.openActivityOverview()
					case 1:
						a.openRankings()
					case 2:
						a.openReminders()
					}
				}
				return
			}
		}
	}
	if a.activityViewOpen() {
		if a.overlayMouse(event) || !a.modalOpen() && a.activityShellMouse(event, atPointer) {
			return
		}
		if a.rankings != nil {
			if left(event, tui.MouseDown) && !a.modalOpen() {
				for _, area := range a.leaderboard.window {
					if area.Contains(atPointer) {
						a.openLiveWindow(area)
						return
					}
				}
			}
			a.rankings.Input(tui.Event{Kind: tui.EventMouse, Mouse: event})
		} else {
			a.reminderMouse(event)
		}
		return
	}
	if event.Kind == tui.MouseMoved {
		a.pointerCue = a.agentHover(atPointer)
	}
	if left(event, tui.MouseDown) && a.goToHit.Contains(atPointer) && a.goToAvailable() {
		a.openGoTo()
		return
	}
	if a.moving != nil {
		if a.overlayMouse(event) {
			return
		}
		if left(event, tui.MouseDown) {
			if hit := a.moveDestinationAt(atPointer); hit != nil {
				a.reviewMoveTo(a.moving, hit.target)
			}
		}
		return
	}
	if left(event, tui.MouseDown) && a.tab == TabAgents && !a.modalOpen() && !a.flow.open && a.moving == nil && a.input == nil {
		for _, item := range a.agentDock {
			if item.area.Contains(atPointer) {
				if a.loading || a.searching || a.workspace.Selected == nil || *a.workspace.Selected != item.target || !a.selectionVisible() {
					return
				}
				a.focus = 0
				a.lastClick = nil
				if item.action == "Attention" {
					a.openAttention()
				} else if item.action == "Palette" {
					a.openPalette()
				} else if item.action == "Actions" {
					a.openRowActions()
				} else {
					a.workspaceAction(item.action)
				}
				return
			}
		}
		for _, jump := range a.agentPulse {
			if jump.area.Contains(atPointer) {
				for i, row := range a.rows() {
					if row.Target == jump.target {
						a.focus = 0
						a.workspaceSelect(i)
						a.lastClick = nil
						break
					}
				}
				return
			}
		}
	}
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
			if a.flow.captionHit.Contains(at) {
				a.toggleFlowText()
				return
			}
			for i, area := range a.flow.choices {
				if area.Contains(at) {
					a.flow.chooseView(flowView(i))
					return
				}
			}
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
					a.flow.echo = nil
					a.selectTab(OpsTab(hit.tab))
					return
				}
			}
		}
		if event.Kind == tui.MouseMoved && a.flow.view == flowGlobe && a.flow.sky.Contains(atPointer) {
			a.flow.lamp = tui.NewRect(atPointer.X, atPointer.Y, 1, 1)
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
		if a.menu != nil {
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
	if left(event, tui.MouseDown) && !a.modalOpen() {
		for _, r := range a.conversation.progressHit {
			if r.Contains(atPointer) {
				a.toggleUpdates(&event.Row)
				return
			}
		}
	}
	if a.seekTalk(event) {
		return
	}
	// The jump chip belongs to the transcript footer.
	if hit := a.conversation.jumpHit; hit != nil && !a.loading && !a.modalOpen() && left(event, tui.MouseDown) && hit.Contains(tui.Position{X: event.Column, Y: event.Row}) {
		a.kept.unfocus()
		a.kept.cancelReading()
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
		if !a.modalOpen() && !a.loading && a.keptRepliesMouse(event) {
			return
		}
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
					// Flow has no filter: typing there must not change one.
					a.searching = false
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
		if a.tab == TabActivity && (a.orch.section != sectionChart || a.showImpact()) {
			if a.dispatchSelection() != a.orch.painted {
				return
			}
			if !a.showImpact() {
				a.focusActivity(sectionAgents)
			}
			if !a.selectRecipient(hit.target) {
				return
			}
		} else {
			a.workspaceSelect(hit.row)
		}
		double := a.lastClick != nil && a.lastClick.row == hit.row && a.nowMS-a.lastClick.atMS <= doubleClickMS
		a.lastClick = nil
		if double && a.tab == TabActivity && (a.orch.section == sectionAgents || a.showImpact() && a.orch.trialMinutes == 0) {
			a.lastClick = nil
			a.dispatchCommand("recipient")
			return
		}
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
		if menu.attention != nil {
			outer = &menu.attention.area
		}
		// Dismissing a menu must never activate the row below.
		if left(event, tui.MouseDown) && (outer == nil || !outer.Contains(tui.Position{X: event.Column, Y: event.Row})) {
			a.menu = nil
			return true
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

// Only decorate live hit targets. Hover never changes the keyboard's action.
func (a *boardApp) agentHover(at tui.Position) tui.Rect {
	if a.goToHit.Contains(at) && a.goToAvailable() {
		return a.goToHit
	}
	find := func(buttons ...*tui.Rect) tui.Rect {
		for _, r := range buttons {
			if r != nil && r.Contains(at) {
				return *r
			}
		}
		return tui.Rect{}
	}
	dialog := func(h tui.DialogHits) tui.Rect {
		for _, r := range h.Fields {
			if r.Contains(at) {
				return r
			}
		}
		return find(h.Buttons...)
	}
	switch {
	case a.digest.held != nil:
		p := a.digest.held
		for _, r := range p.arrivals {
			if r.Contains(at) {
				return r
			}
		}
		for _, c := range p.controls {
			if c.area.Contains(at) {
				return c.area
			}
		}
		if r := p.areas.Content; r.Contains(at) && p.offset+int(at.Y-r.Y) < len(p.page.items) {
			return tui.NewRect(r.X, at.Y, r.Width, 1)
		}
		return tui.Rect{}
	case a.flow.open && !a.modalOpen():
		f := &a.flow
		if m, ok := f.memberAt(at); ok {
			return m.area
		}
		return find(&f.captionHit, &f.viewHit, &f.choices[0], &f.choices[1], &f.rotate[0], &f.rotate[1])
	case a.menu != nil || a.memberSession != nil || a.rowTool != nil:
		return tui.Rect{}
	case a.settings != nil && a.settings.host != nil:
		o := a.settings
		if o.editing != nil {
			return find(o.host.buttons...)
		}
		if o.editing == nil && o.ui.frame != nil && o.ui.frame.List != nil {
			for _, row := range o.ui.frame.List.Geometry {
				if row.Visible.Contains(at) && strings.HasPrefix(row.ID, "pick:") {
					return row.Visible
				}
			}
		}
		return tui.Rect{}
	case a.namePrompt != nil:
		return dialog(a.namePrompt.hits)
	case a.confirm != nil:
		return dialog(a.confirm.hits)
	case a.moving != nil:
		if hit := a.moveDestinationAt(at); hit != nil {
			return hit.area
		}
		return tui.Rect{}
	case a.planFormShown():
		if h := a.orch.form.hours; h != nil {
			for _, c := range h.targets {
				if c.area.Contains(at) {
					return c.area
				}
			}
			return dialog(h.hits)
		}
		for _, c := range a.orch.form.options {
			if c.area.Contains(at) {
				return c.area
			}
		}
		for _, r := range a.orch.form.picks {
			if r.Contains(at) {
				return r
			}
		}
		return dialog(a.orch.form.hits)
	case a.terminalKeys != nil:
		return dialog(a.terminalKeys.hits)
	case a.newMember != nil && a.newMember.shown:
		if e := a.newMember.edit; e != nil && a.newMember.list == nil {
			return dialog(e.hits)
		}
		h := a.newMember.hits
		for _, f := range h.fields {
			if f.area.Contains(at) {
				return f.area
			}
		}
		return find(h.first, h.apply, h.discard)
	case a.form != nil && a.form.shown:
		d := a.form
		if d.close != nil {
			return dialog(d.close.hits)
		}
		if d.stage == stageFields && d.editorArea.Contains(at) {
			return d.editorArea
		}
		return find(d.controls[:]...)
	case !a.modalOpen() && !a.flow.open:
		if a.tab == TabActivity {
			for _, h := range a.orch.hits {
				if h.area.Contains(at) {
					return h.area
				}
			}
			for _, h := range a.hits {
				if h.kind == hitRow && h.area.Contains(at) {
					return h.area
				}
			}
		}
		if a.tab == TabAgents {
			for _, hit := range a.conversation.progressHit {
				if hit.Contains(at) {
					return hit
				}
			}
			if tr := a.conversation.track; tr != nil && !tr.area.IsEmpty() {
				if r := find(&tr.area); !r.IsEmpty() {
					return r
				}
			}
			if r := find(&a.kept.findHit, &a.kept.readHit, a.kept.heading, a.kept.collapsedHit, a.conversation.jumpHit, a.kept.badge); !r.IsEmpty() {
				return r
			}
			for _, hit := range a.kept.hits {
				if hit.unpin != nil && hit.unpin.Contains(at) {
					return *hit.unpin
				}
				if hit.area.Contains(at) {
					return hit.area
				}
			}
		}
		for _, h := range a.workspaceActions {
			if (h.owner.Kind == TargetSquad || h.owner.Kind == TargetPool) && h.area.Contains(at) {
				return h.area
			}
		}
		for _, item := range a.agentDock {
			if item.area.Contains(at) {
				return item.area
			}
		}
		for _, jump := range a.agentPulse {
			if jump.area.Contains(at) {
				return jump.area
			}
		}
		if a.tab == TabAgents {
			for _, hit := range a.hits {
				if hit.kind == hitRow && hit.area.Contains(at) {
					return hit.area
				}
			}
		}
		return find(a.driverChipArea)
	}
	return tui.Rect{}
}
