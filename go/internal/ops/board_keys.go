package ops

import (
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The board's keys (board/app.rs key_effect, app/workspace.rs
// workspace_key and workspace_action): who owns a key, then the bound
// workspace action. Effects that run commands join with the action lane.

// eventName is the binding name of a key, as app.rs event_name writes it.
func eventName(key tui.KeyEvent) (string, bool) {
	if key.Modifiers.Intersects(tui.KeyModHyper | tui.KeyModMeta) {
		return "", false
	}
	// Control letters keep their case normalization.
	if key.Modifiers&^tui.KeyModShift == tui.KeyModControl && key.Code.Kind == tui.KeyChar {
		return "ctrl-" + string(unicode.ToLower(key.Code.Char)), true
	}
	modified := key.Modifiers.Intersects(tui.KeyModControl | tui.KeyModAlt | tui.KeyModSuper)
	var name string
	switch code := key.Code; code.Kind {
	case tui.KeyChar:
		switch c := code.Char; {
		case c == ' ':
			name = "space"
		case c == '！' && !modified:
			name = "！"
		case c > ' ' && c < 0x7f:
			name = string(c)
			if modified {
				name = strings.ToLower(name)
			}
		default:
			return "", false
		}
	case tui.KeyEnter:
		name = "enter"
	case tui.KeyUp:
		name = "up"
	case tui.KeyDown:
		name = "down"
	case tui.KeyLeft:
		name = "left"
	case tui.KeyRight:
		name = "right"
	case tui.KeyBackspace:
		name = "backspace"
	case tui.KeyBackTab:
		name = "backtab"
	case tui.KeyTab:
		name = "tab"
		if key.Modifiers.Contains(tui.KeyModShift) {
			name = "backtab"
		}
	case tui.KeyDelete:
		name = "delete"
	case tui.KeyEsc:
		name = "esc"
	case tui.KeyHome:
		name = "home"
	case tui.KeyEnd:
		name = "end"
	case tui.KeyPageUp:
		name = "pageup"
	case tui.KeyPageDown:
		name = "pagedown"
	case tui.KeyF:
		name = "f" + strconv.Itoa(int(code.F))
	default:
		return "", false
	}
	prefixes := ""
	for _, each := range []struct {
		modifier tui.KeyModifiers
		prefix   string
	}{{tui.KeyModControl, "ctrl-"}, {tui.KeyModAlt, "alt-"}, {tui.KeyModSuper, "super-"}} {
		if key.Modifiers.Contains(each.modifier) {
			prefixes += each.prefix
		}
	}
	kind := key.Code.Kind
	if key.Modifiers.Contains(tui.KeyModShift) && (modified || kind != tui.KeyChar && kind != tui.KeyTab && kind != tui.KeyBackTab) {
		prefixes += "shift-"
	}
	return prefixes + name, true
}

func plainKey(code tui.KeyCode) tui.KeyEvent { return tui.NewKeyEvent(code, tui.KeyModNone) }

// backKey is bound to member-back (Ctrl-g by default); it never reaches a member.
func (a *boardApp) backKey(key tui.KeyEvent) bool {
	name, ok := eventName(key)
	if !ok {
		return false
	}
	action := a.effectiveBindings()[name]
	return action != nil && uiIs(action, "MemberBack")
}

// frameKey: a framed member's dialog or menu takes its keys first; the
// back key returns to the board; every other key is the program's.
func (a *boardApp) frameKey(key tui.KeyEvent) bool {
	if !a.isFramed() {
		return false
	}
	a.notice = nil
	if a.backKey(key) {
		a.closeMemberFrame()
		return true
	}
	if choices, open := a.frameDialog(); open {
		// A key that belongs to typing the question interrupted changes nothing:
		// neither the choice nor what it selects.
		now := a.choosesNow(key)
		switch kind := key.Code.Kind; {
		case kind == tui.KeyUp && now:
			a.terminal.cursor = (a.terminal.cursor + len(choices) - 1) % len(choices)
		case (kind == tui.KeyDown || kind == tui.KeyTab) && now:
			a.terminal.cursor = (a.terminal.cursor + 1) % len(choices)
		case kind == tui.KeyEsc && now:
			a.terminal.dismiss()
		case kind == tui.KeyEnter && now:
			a.frameAct(choices[min(a.terminal.cursor, len(choices)-1)].hit)
		case a.terminal.ask == nil:
			a.typeInTerminal(tui.Event{Kind: tui.EventKey, Key: key})
		}
		return true
	}
	a.notice = nil
	if menu := a.terminal.menu; menu != nil {
		rows := a.menuEntries(*menu)
		step := func(by int) {
			for range rows {
				a.terminal.cursor = ((a.terminal.cursor+by)%len(rows) + len(rows)) % len(rows)
				if rows[a.terminal.cursor].hit != nil {
					return
				}
			}
		}
		switch key.Code.Kind {
		case tui.KeyEsc:
			a.terminal.setMenu(nil)
		case tui.KeyUp:
			step(-1)
		case tui.KeyDown:
			step(1)
		case tui.KeyEnter:
			if a.terminal.cursor < len(rows) && rows[a.terminal.cursor].hit != nil {
				a.frameAct(*rows[a.terminal.cursor].hit)
			}
		case tui.KeyChar:
			for _, row := range rows {
				if row.key == string(key.Code.Char) && row.hit != nil {
					a.frameAct(*row.hit)
					break
				}
			}
		}
		return true
	}
	if open := a.terminal.open; open != nil && open.view.condition.ended() && key.Code.Kind == tui.KeyEnter {
		a.terminal.recheck(open.identity)
		a.terminal.sync(nil, nil)
		return true
	}
	if a.endedKey(key) {
		return true
	}
	a.typeInTerminal(tui.Event{Kind: tui.EventKey, Key: key})
	return true
}

// terminalTypingKey: while typing in the right panel every key is the
// terminal's, except the back key, which returns to the list.
func (a *boardApp) terminalTypingKey(key tui.KeyEvent) bool {
	a.settleTyping()
	m := &a.terminals
	if a.typingLost() {
		if a.say(m.lost); key.Code.Kind == tui.KeyEsc || a.backKey(key) {
			m.lost, a.notice = "", nil
		}
		return true
	}
	if a.isFramed() || !a.typingHere() {
		return false
	}
	_, row := a.selectedTerminal()
	ended := a.terminals.typing != nil && a.terminalEnded(row)
	if a.backKey(key) || ended && key.Modifiers == tui.KeyModNone && key.Code.Kind == tui.KeyEsc {
		a.leaveTyping()
	} else {
		a.typeInTerminal(tui.Event{Kind: tui.EventKey, Key: key})
	}
	return true
}

func dialogTab(key tui.KeyEvent) bool {
	return key.Kind != tui.KeyRelease && !key.Modifiers.Intersects(tui.KeyModAlt|tui.KeyModControl) && (key.Code.Kind == tui.KeyTab || key.Code.Kind == tui.KeyBackTab)
}
func backTab(key tui.KeyEvent) bool {
	return key.Code.Kind == tui.KeyBackTab || key.Modifiers.Contains(tui.KeyModShift)
}
func nextStop(i, n int, reverse bool) int {
	if reverse {
		return (i + n - 1) % n
	}
	return (i + 1) % n
}

// Traverse explicit controls in paint order. A radio group is one stop;
// only its arrow keys or a click change the chosen value.
func agentDialogKey(state *tui.DialogState, kind tui.DialogKind, key tui.KeyEvent, fields []tui.FieldKind, buttons []tui.Button, radio int) tui.DialogInput {
	if kind == tui.DialogConfirm && len(fields) == 0 && key.Modifiers == tui.KeyModNone {
		if key.Code.Kind == tui.KeyDown {
			key.Code.Kind = tui.KeyRight
		}
		if key.Code.Kind == tui.KeyUp {
			key.Code.Kind = tui.KeyLeft
		}
	}
	if !dialogTab(key) {
		return state.Key(kind, key, fields, buttons)
	}
	var stops []tui.Focus
	for i := range fields {
		if radio >= 0 && i < 4 && i != radio {
			continue
		}
		stops = append(stops, tui.Focus{Kind: tui.FocusField, Index: i})
	}
	for i, b := range buttons {
		if b.IsEnabled() {
			stops = append(stops, tui.Focus{Kind: tui.FocusButtons, Index: i})
		}
	}
	if len(stops) > 0 {
		at := 0
		for i, stop := range stops {
			if stop == state.Focus {
				at = i
			}
		}
		state.Focus = stops[nextStop(at, len(stops), backTab(key))]
	}
	return tui.DialogInput{Kind: tui.DialogInputIgnored}
}

// Wheel navigation keeps the caret in the visible field window.
func scrollFields(event tui.Event, scroll *tui.ScrollState, hits tui.DialogHits, state *tui.DialogState) bool {
	if hits.Content.IsEmpty() || scroll.Limit() == 0 || !scroll.Input(event) {
		return false
	}
	first := scroll.Offset()
	last := first + int(hits.Content.Height) - 1
	i := first
	if f := state.Focus; f.Kind == tui.FocusField {
		i = min(max(first, f.Index), last)
	}
	state.Focus = tui.Focus{Kind: tui.FocusField, Index: i}
	return true
}

// overlayKey is a key for the shown overlay, if one owns it.
func (a *boardApp) overlayKey(key tui.KeyEvent) bool {
	if a.rowTool != nil {
		a.rowDialogEvent(tui.Event{Kind: tui.EventKey, Key: key})
		return true
	}
	esc := key.Code.Kind == tui.KeyEsc
	switch {
	case a.memberSession != nil:
		a.memberSessionEvent(tui.Event{Kind: tui.EventKey, Key: key})
		return true
	case a.menu != nil && (a.menu.anchor != nil || a.planFormShown() && a.confirm == nil):
		a.menuKey(key)
		return true
	case a.namePrompt != nil:
		a.nameEvent(tui.Event{Kind: tui.EventKey, Key: key})
		return true
	case a.confirm != nil:
		a.confirmEvent(&key, nil)
		return true
	case a.standalone.shown && a.standalone.page != nil:
		a.standaloneEvent(tui.Event{Kind: tui.EventKey, Key: key})
		return true
	case a.providerAnswer.shown():
		a.providerAnswerEvent(tui.Event{Kind: tui.EventKey, Key: key})
		return true
	case a.terminalKeys != nil:
		a.terminalKeysEvent(tui.Event{Kind: tui.EventKey, Key: key})
		return true
	case a.pastePreviewShown():
		a.pastePreviewEvent(tui.Event{Kind: tui.EventKey, Key: key})
		return true
	case a.unreadOverlay != nil && a.help == nil:
		a.unreadOverlayEvent(tui.Event{Kind: tui.EventKey, Key: key})
		return true
	case a.newMember != nil && a.newMember.shown:
		a.newMemberKey(key)
		return true
	case a.quotaDetails != nil:
		a.quotaDetailsEvent(tui.Event{Kind: tui.EventKey, Key: key})
		return true
	case a.restartBatch != nil:
		a.restartBatchKey(key)
		return true
	case a.idleEditor != nil && a.idleEditor.shown:
		a.idleAlertEvent(tui.Event{Kind: tui.EventKey, Key: key})
		return true
	case a.roomChecklistShown():
		a.roomChecklistEvent(tui.Event{Kind: tui.EventKey, Key: key})
		return true
	case a.orch.jobText != nil:
		if key.Code.Kind == tui.KeyEsc || key.Code == tui.CharKey('q') {
			a.orch.jobText = nil
		} else if key.Code == tui.CharKey('y') && a.orch.jobText.sources != nil {
			if len(a.orch.jobText.sources) == 0 {
				a.say("Digest reported no price sources to copy.")
			} else {
				a.copyJob(strings.Join(a.orch.jobText.sources, "\n"), copyDestination)
			}
		} else {
			a.orch.jobText.scroll.Input(tui.Event{Kind: tui.EventKey, Key: key})
		}
		return true
	case a.orch.why != nil:
		a.orchWhyEvent(tui.Event{Kind: tui.EventKey, Key: key})
		return true
	case a.planFormShown() && a.confirm == nil:
		a.activityPlanEvent(tui.Event{Kind: tui.EventKey, Key: key})
		return true
	case a.notesModal() && a.help == nil:
		a.notesEvent(tui.Event{Kind: tui.EventKey, Key: key})
		return true
	case a.offline.dialog != nil && a.offline.dialog.shown:
		switch {
		case esc:
			a.offline.dialog.shown = false
		case key.Code.Kind == tui.KeyUp:
			a.offlineResumeKey("up")
		case key.Code.Kind == tui.KeyDown:
			a.offlineResumeKey("down")
		case key.Code.Kind == tui.KeyHome:
			a.offlineResumeKey("home")
		case key.Code.Kind == tui.KeyEnd:
			a.offlineResumeKey("end")
		case key.Code.Kind == tui.KeyEnter:
			a.offlineResumeKey("enter")
		case key.Code.Kind == tui.KeyChar && (key.Code.Char == 'n' || key.Code.Char == 'a'):
			a.offlineResumeKey(string(key.Code.Char))
		}
		return true
	case a.form != nil && a.form.shown && a.form.close != nil:
		if esc {
			a.workspaceClose()
			a.input = nil
			return true
		}
		a.closeMemberEvent(&key, nil)
		return true
	case a.form != nil && a.form.shown:
		a.workspaceFormKey(key)
		return true
	case a.recovery != nil && a.recovery.active:
		a.recoveryEvent(tui.Event{Kind: tui.EventKey, Key: key})
		return true
	case a.panels != nil:
		a.panelsEvent(tui.Event{Kind: tui.EventKey, Key: key})
		return true
	case a.themePicker != nil:
		a.themePickerEvent(tui.Event{Kind: tui.EventKey, Key: key})
		return true
	case a.coreSettings != nil:
		a.coreSettingsEvent(tui.Event{Kind: tui.EventKey, Key: key})
		return true
	case a.settings != nil && a.menu == nil:
		a.settingsEvent(tui.Event{Kind: tui.EventKey, Key: key})
		return true
	case a.menu != nil:
		// Menus opened from Help or Settings take the keys until they close.
		a.menuKey(key)
		return true
	case a.help != nil:
		// The lowest overlay: dialogs opened from its rows take keys first.
		a.helpEvent(tui.Event{Kind: tui.EventKey, Key: key})
		return true
	}
	return false
}

// key is one key press on the board.
func (a *boardApp) key(key tui.KeyEvent) {
	a.pointerCue = tui.Rect{}
	if key.Kind == tui.KeyRelease {
		return
	}
	if a.frameKey(key) || a.terminalTypingKey(key) {
		return
	}
	a.notice = nil
	interrupt := key.Modifiers.Contains(tui.KeyModControl) && key.Code == tui.CharKey('c')
	if interrupt && a.confirm == nil && a.standalone.shown && a.standalone.running() {
		a.standaloneTaskDo(a.standalone.stop())
		a.syncTalkRunCard()
		return
	}
	if a.editChord(key) {
		return
	}
	if interrupt {
		a.quit = true
		return
	}
	a.routeKey(key)
}

// routeKey gives key to the surface that has the keys now.
func (a *boardApp) routeKey(key tui.KeyEvent) {
	if a.palette != nil {
		a.paletteKey(key)
		return
	}
	if a.labelStudio != nil {
		a.labelKey(key)
		return
	}
	a.kept.hover = nil
	if a.keepPickerKey(key) {
		return
	}
	if a.saved.moving != nil && a.savedMovingKey(key) {
		return
	}
	if a.moving != nil && a.movingKey(key) {
		return
	}
	if a.overlayKey(key) {
		return
	}
	if key.Modifiers == 0 && a.liveBoard() && a.input == nil && !a.modalOpen() && !a.searching && !a.keptBrowserActive() {
		if key.Code == tui.CharKey('5') && a.bindings()["5"] == nil {
			a.openReminders()
			return
		}
	}
	if a.activityViewOpen() {
		a.activityViewKey(key)
		return
	}
	if a.keptBrowserKey(key) {
		return
	}
	if a.searching && a.input == nil && !a.modalOpen() {
		a.searchKey(key)
		return
	}
	if key.Modifiers == tui.KeyModControl && key.Code == tui.CharKey('s') && a.conversation.sendNowHit != nil && !a.modalOpen() &&
		(a.composerFocused() || a.input == nil && a.bindings()["ctrl-s"] == nil) {
		a.pressSendNow()
		return
	}
	if a.input == nil && !a.modalOpen() && !a.searching && key.Code == tui.CharKey('W') && !key.Modifiers.Intersects(tui.KeyModControl|tui.KeyModAlt) && a.bindings()["W"] == nil {
		a.chooseLiveWindow(a.liveWindowChoice().Next())
		return
	}
	if key.Code == tui.FKey(12) && key.Modifiers == 0 && a.input == nil && !a.modalOpen() && !a.searching && a.bindings()["f12"] == nil {
		a.showPerformance = !a.showPerformance
		return
	}
	if key.Modifiers == tui.KeyModControl && key.Code == tui.CharKey('p') && a.goToAvailable() {
		a.openGoTo()
		return
	}
	if a.usKey(key) {
		return
	}
	if a.glanceKey(key) {
		return
	}
	if a.flowKey(key) {
		return
	}
	if a.updatesKey(key) {
		return
	}
	if key.Code == tui.CharKey('3') && key.Modifiers == 0 && a.liveBoard() && a.input == nil && !a.modalOpen() && !a.searching && a.bindings()["3"] == nil {
		a.flow.open = true
		return
	}
	// `v` swaps the chat and the agent's live screen, unless `v` is bound.
	if pane, ok := a.focusedPane(); ok && pane == PaneReplies && !a.searching && a.input == nil && !a.modalOpen() &&
		key.Code == tui.CharKey('v') && key.Modifiers == 0 && a.bindings()["v"] == nil && a.conversationTarget() != nil {
		a.toggleScreen()
		return
	}
	if a.input == nil && !a.modalOpen() && !a.searching && a.memberLinkKey(key) {
		return
	}
	if a.ownsKeepReplyKey() {
		if name, ok := eventName(key); ok {
			if action := a.bindings()[name]; action != nil && uiIs(action, "KeepReply") {
				a.perform(action)
				return
			}
		}
	}
	if a.notesKey(key) {
		return
	}
	// Leave a nested reader before clearing the committed roster query.
	if a.kept.focused && key.Code.Kind == tui.KeyEsc && a.keptRepliesKey(key) {
		return
	}
	// A focused checklist gets Escape before a committed search does.
	if a.input == nil && !a.modalOpen() && key.Code.Kind == tui.KeyEsc && a.workspace.Query != "" {
		a.searchKey(key)
		return
	}
	if a.input != nil && a.input.compose == composeTalk {
		a.talkKey(key)
		return
	}
	if !a.modalOpen() && a.selectionKey(key) {
		return
	}
	if !a.modalOpen() && a.providerAnswerKey(key) {
		return
	}
	if !a.modalOpen() && a.input == nil && !a.searching && a.savedRowKey(key) {
		return
	}
	if a.cronKey(key) || a.digestKey(key) {
		return
	}
	a.workspaceKey(key)
}

// leaveReplies goes back from the chat to the list that it was opened from.
func (a *boardApp) leaveReplies() {
	a.focus = 0
	if a.returnToActivity {
		a.selectTab(TabActivity)
	}
}

func (a *boardApp) workspaceKey(key tui.KeyEvent) {
	if a.keptRepliesKey(key) {
		return
	}
	if pane, ok := a.focusedPane(); ok && pane == PaneReplies && key.Code.Kind == tui.KeyEsc {
		a.leaveReplies()
		return
	}
	if a.orchKey(key) {
		return
	}
	name, ok := eventName(key)
	if !ok {
		return
	}
	// Shift-Tab walks the Activity sections backwards.
	if action := a.bindings()[name]; action != nil && !action.Retired && name == "backtab" && action.UI != nil && action.UI.action == "OrchestrationSection" && a.orchBound("OrchestrationSection", true) {
		return
	}
	if action := a.bindings()[name]; action != nil && !action.Retired {
		a.perform(action)
		return
	}
	if name == "A" && a.tab == TabAgents && a.input == nil && !a.modalOpen() && !a.searching {
		a.openAttention()
		return
	}
	if name == "p" && a.tab == TabAgents && a.input == nil && !a.modalOpen() && !a.searching {
		a.openPalette()
		return
	}
	if name == "i" && a.tab == TabAgents && a.driverKeys != nil {
		a.showDriverKeys()
		return
	}
	// ^L opens the checklist everywhere (#7256): on a squad, its room's.
	if selected := a.workspace.Selected; name == "ctrl-l" && selected != nil && selected.Kind == TargetSquad {
		a.openRoomChecklist(selected.Room)
	}
}

// workspaceSelect selects the shown row at index, clamped.
func (a *boardApp) workspaceSelect(index int) {
	rows := a.rows()
	if len(rows) == 0 {
		return
	}
	target := rows[min(max(index, 0), len(rows)-1)].Target
	a.workspace.Selected = &target
	if m := &a.terminals; m.opening != nil || m.typing != nil && *m.typing != target.Terminal {
		// A click chose another row while a terminal had the keys.
		a.leaveTyping()
	}
	a.terminals.lost = ""
	a.follow = true
}

func (a *boardApp) selectedIndex() int {
	for index, row := range a.rows() {
		if a.workspace.Selected != nil && row.Target == *a.workspace.Selected {
			return index
		}
	}
	return 0
}

// workspaceAction is one bound workspace UI action.
func (a *boardApp) workspaceAction(name string) {
	switch name {
	case "Quit":
		a.quit = true
	case "Help":
		a.openHelp(false)
	case "Agents":
		a.selectTab(TabAgents)
	case "Activity":
		a.selectTab(TabActivity)
	case "Previous":
		a.workspaceSelect(a.selectedIndex() - 1)
	case "Next":
		a.workspaceSelect(a.selectedIndex() + 1)
	case "First":
		a.workspaceSelect(0)
	case "Last":
		a.workspaceSelect(len(a.rows()) - 1)
	case "PageUp", "PageDown":
		if a.pageChat(name == "PageUp") {
			return
		}
		step := a.pageLines(PaneRows)
		if name == "PageUp" {
			step = -step
		}
		at := a.selectedIndex()
		offset := a.scrollOffset(PaneRows)
		if a.tab == TabActivity {
			visible := a.activityVisibleRows()
			if len(visible) > 0 {
				index := max(slices.Index(visible, at), offset)
				a.workspaceSelect(visible[min(max(index+step, 0), len(visible)-1)])
			}
		} else {
			a.workspaceSelect(max(at, offset) + step)
		}
	case "UsageControls":
		a.openDigestWindow()
	case "DigestDetails":
		if a.tab == TabActivity {
			a.openEstimateBasis()
		} else {
			a.say("Estimate basis is on Activity.")
		}
	case "ScrollUp":
		a.scrollPane(PaneReplies, scrollStep{lines: -1})
	case "ScrollDown":
		a.scrollPane(PaneReplies, scrollStep{lines: 1})
	case "ScrollPageUp":
		a.scrollPane(PaneReplies, scrollStep{pages: -1})
	case "ScrollPageDown":
		a.scrollPane(PaneReplies, scrollStep{pages: 1})
	case "ScrollTop":
		a.scrollPane(PaneReplies, scrollStep{top: true})
	case "ScrollBottom":
		a.scrollPane(PaneReplies, scrollStep{bottom: true})
	case "Search":
		a.focus, a.searching = 0, true
		a.searchEditor = tui.NewEditor(a.workspace.Query)
	case "ClearScope":
		a.workspace.Visibility.Scope = nil
	case "Fold", "Expand":
		a.foldOrExpand(name == "Fold")
	case "RunCommand":
		a.openStandalone()
		return
	case "TerminalNew":
		owner := a.terminalsOwner()
		if owner == nil {
			return
		}
		if !slices.Contains(a.boundMembers(), *owner) {
			a.say(a.noTerminals(*owner))
			return
		}
		a.terminals.open(*owner)
	case "TerminalType":
		a.terminalType()
	case "TerminalFullScreen":
		if _, row := a.selectedTerminal(); row != nil {
			if row.ended {
				a.say("This terminal has ended; x removes it.")
				return
			}
			a.terminals.typing = nil
			a.terminal.openFrame(row.id)
		}
	case "OpenWeb":
		a.submitBrowser("Opening the web UI…", openWeb)
	case "Manage":
		a.manageSquad()
	case "HideSquad", "ShowSquad":
		a.setSquadHidden(name == "HideSquad")
	case "CycleTokRange", "CycleActivityWindow", "DigestPreviousWindow":
		step := 1
		if name == "DigestPreviousWindow" {
			step = -1
		}
		a.chooseLiveWindow(ActivityWindow((int(a.liveWindowChoice()) + step + len(chartRange)) % len(chartRange)))
	case "ReverseSort", "Sort":
		order := a.order()
		if name == "Sort" {
			order.agents = (order.agents + 1) % 3
		} else {
			order.reversed = !order.reversed
		}
		a.workspace.order = &order
		a.follow = true
		a.hits = nil
	case "TerminalRename":
		a.openTerminalRename()
	case "DiscoverAgents":
		a.discoverAgents()
	case "TerminalClose":
		a.terminalClose()
	case "MemberBack":
		a.closeMemberFrame()
	case "CreateSquad":
		a.workspaceBegin(kindCreate)
	case "RemoveMembership":
		a.workspaceBegin(kindRemove)
	case "NewMember":
		a.openNewMember()
	case "MemberLabel":
		a.openMemberLabel()
	case "Rename":
		a.openMemberEdit()
		if c := a.newMember; c != nil && c.edit != nil {
			c.edit.rename = true
		}
	case "SwitchTool":
		a.openMemberEdit()
		if c := a.newMember; c != nil && c.edit != nil && c.shown && c.edit.target.squad == nil {
			c.edit.dialog.Focus = tui.Focus{Kind: tui.FocusField, Index: 1}
		}
	case "IdleAlert":
		a.openIdleAlert(nil)
	case "QuotaDetails":
		a.openQuotaDetails()
	case "WorkspaceSnapshots":
		a.openRecovery()
	case "Unread":
		a.workspaceUnread()
	case "KeepReply":
		a.toggleKeepReply()
	case "KeepMessage":
		a.openKeepPicker()
	case "MarkRead":
		a.markReadSelected()
	case "MemberSession":
		a.openMemberSession()
	case "MemberNotes":
		a.openNotes()
	case "Timers", "AllTimers":
		a.openCronList(name == "AllTimers")
	case "MonitorDetails":
		a.selectRightTab(RightMeasure)
	case "MoveMembership":
		a.beginMembershipMove()
	case "PaneTalk":
		a.selectRightTab(RightTalk)
	case "PaneMeasure":
		a.selectRightTab(RightMeasure)
	case "RenameMember":
		a.workspaceBegin(kindRenameMember)
	case "RemoveMember":
		a.removeMember()
	case "DeleteSquad":
		a.deleteSquadBegin()
	case "OrderMember":
		a.beginMove()
	}
}

// foldOrExpand folds or expands the selected row (workspace_action Fold/Expand).
func (a *boardApp) foldOrExpand(fold bool) {
	if !a.selectionVisible() {
		a.say("The selected target is hidden or unavailable; select a visible target explicitly.")
		return
	}
	target := a.workspace.Selected
	if target == nil || target.Kind == TargetDigestAll {
		return
	}
	snapshot := a.snapshot()
	switch target.Kind {
	case TargetMember:
		if len(a.terminals.rows(target.Identity)) > 0 || snapshot != nil && a.workspace.memberHasChildren(*target, &snapshot.Roster) {
			if a.workspace.FoldedMembers == nil {
				a.workspace.FoldedMembers = map[OpsTarget]bool{}
			}
			if fold {
				a.workspace.FoldedMembers[*target] = true
			} else {
				delete(a.workspace.FoldedMembers, *target)
			}
		}
	case TargetTerminal:
		// A terminal leaf folds its owner branch and selects the owner.
		if fold {
			parent := *target
			parent.Kind, parent.Terminal = TargetMember, ""
			if a.workspace.FoldedMembers == nil {
				a.workspace.FoldedMembers = map[OpsTarget]bool{}
			}
			a.workspace.FoldedMembers[parent] = true
			a.workspace.Selected = &parent
		}
	default:
		var expanded bool
		switch target.Kind {
		case TargetPool:
			expanded = a.workspace.PoolExpanded
		case TargetHidden:
			expanded = a.workspace.Visibility.RevealHidden
		case TargetSquad:
			expanded = a.workspace.Expanded[target.Room]
		}
		if fold != expanded {
			return
		}
		switch target.Kind {
		case TargetPool:
			a.workspace.PoolExpanded = !expanded
		case TargetHidden:
			a.workspace.Visibility.RevealHidden = !expanded
		case TargetSquad:
			if a.workspace.Expanded == nil {
				a.workspace.Expanded = map[string]bool{}
			}
			a.workspace.Expanded[target.Room] = !expanded
		}
	}
}
