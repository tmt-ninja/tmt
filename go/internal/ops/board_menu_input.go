package ops

import (
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The action menu's input (app.rs menu_key, menu_mouse and Menu::step):
// arrows or j/k move over choosable rows, Enter or an entry's key runs it,
// Esc or q closes; a press on a painted row runs it and the wheel moves.

// step moves the selection by delta choosable entries.
func (m *boardMenu) step(delta int) {
	direction := 1
	if delta < 0 {
		direction, delta = -1, -delta
	}
	at := m.selected
	for ; delta > 0; delta-- {
		prior := at
		for next := at + direction; next >= 0 && next < len(m.entries); next += direction {
			if kind := m.entries[next].kind; kind != choiceRule && kind != choiceHeading && kind != choiceInfo {
				at = next
				break
			}
		}
		if prior == at {
			break
		}
	}
	m.selected = at
}

func (a *boardApp) menuKey(key tui.KeyEvent) {
	menu := a.menu
	menu.hovered = tui.Rect{}
	if menu.attention != nil && key.Modifiers == tui.KeyModControl && key.Code == tui.CharKey('o') {
		if it := menu.attention.selected(menu); it != nil {
			a.attentionHeld(it)
		}
		return
	}
	if menu.attention != nil && key.Modifiers == tui.KeyModControl && key.Code == tui.CharKey('t') {
		if item := menu.attention.selected(menu); item != nil {
			a.openAttentionItem(item, true)
		}
		return
	}
	if a.menuFindKey(key) {
		return
	}
	var chosen *boardMenuEntry
	switch code := key.Code; {
	case dialogTab(key):
		if backTab(key) {
			menu.step(-1)
		} else {
			menu.step(1)
		}
		return
	case code == tui.CharKey('z') && menu.anchor != nil:
		for index := range menu.entries {
			if menu.entries[index].key == hostActionKey {
				chosen = &menu.entries[index]
			}
		}
	case code.Kind == tui.KeyEsc || code == tui.CharKey('q'):
		// Esc on a full view goes back to its popover.
		if target, anchor, ok := a.destinationFullMenu(); ok && code.Kind == tui.KeyEsc {
			a.menu = nil
			switch target.kind {
			case linkURL:
				a.linkPopover(target.value, anchor)
			case linkFile:
				a.filePopover(target.value, anchor)
			case linkCommand:
				a.showCommandMenu(*target.command, anchor, a.links.popoverTranscript)
			}
			return
		}
	case code.Kind == tui.KeyHome || code.Kind == tui.KeyEnd || code.Kind == tui.KeyPageUp || code.Kind == tui.KeyPageDown:
		delta := len(menu.entries)
		if (code.Kind == tui.KeyPageUp || code.Kind == tui.KeyPageDown) && menu.surface != nil && menu.surface.state != nil {
			if frame := menu.surface.state.frame; frame != nil && frame.List != nil {
				delta = max(1, int(frame.List.Viewport.Height)-1)
			}
		}
		if code.Kind == tui.KeyHome || code.Kind == tui.KeyPageUp {
			delta = -delta
		}
		menu.step(delta)
		return
	case code.Kind == tui.KeyUp || code == tui.CharKey('k'):
		menu.step(-1)
		return
	case code.Kind == tui.KeyDown || code == tui.CharKey('j'):
		menu.step(1)
		return
	case code.Kind == tui.KeyEnter:
		if menu.selected < len(menu.entries) {
			chosen = &menu.entries[menu.selected]
		}
	default:
		name, ok := eventName(key)
		if !ok {
			return
		}
		found := false
		for index := range menu.entries {
			if menu.entries[index].key == name {
				chosen, found = &menu.entries[index], true
				break
			}
		}
		if !found {
			return
		}
	}
	if chosen == nil && menu.discovery {
		a.discovery.menu = menu
	}
	if chosen != nil && chosen.kind == choiceInfo {
		return
	}
	a.menu = nil
	if chosen != nil {
		if menu.labelTarget != nil && strings.HasPrefix(chosen.id, "label:") && (a.workspace.Selected == nil || *menu.labelTarget != *a.workspace.Selected || !a.selectionVisible()) {
			a.say("Selection changed. Reopen labels on the intended agent.")
			return
		}
		a.menuChoose(*chosen)
	}
}

func (a *boardApp) menuMouse(event tui.MouseEvent) {
	menu := a.menu
	menu.hovered = tui.Rect{}
	if panel := menu.attention; panel != nil {
		at := tui.Position{X: event.Column, Y: event.Row}
		for i, area := range panel.buttons {
			if !area.Contains(at) {
				continue
			}
			if event.Kind == tui.MouseMoved {
				menu.hovered = area
			}
			if left(event, tui.MouseDown) && panel.painted != nil && panel.painted == panel.selected(menu) {
				if i == 2 {
					a.attentionHeld(panel.painted)
				} else {
					a.openAttentionItem(panel.painted, i == 1)
				}
			}
			return
		}
	}
	if menu.surface == nil || menu.surface.state == nil || menu.surface.state.frame == nil || menu.surface.state.frame.List == nil {
		return
	}
	list := menu.surface.state.frame.List
	at := tui.Position{X: event.Column, Y: event.Row}
	if !list.Viewport.Contains(at) {
		return
	}
	switch event.Kind {
	case tui.MouseScrollUp:
		menu.step(-1)
	case tui.MouseScrollDown:
		menu.step(1)
	case tui.MouseDown, tui.MouseMoved:
		if event.Kind == tui.MouseDown && event.Button != tui.MouseLeft {
			return
		}
		for index := len(list.Geometry) - 1; index >= 0; index-- {
			row := list.Geometry[index]
			if !row.Visible.Contains(at) {
				continue
			}
			enabled := false
			for _, held := range menu.surface.rows {
				enabled = enabled || held.ID == row.ID && !held.Disabled
			}
			entry, err := strconv.Atoi(strings.TrimPrefix(row.ID, "entry-"))
			if enabled && err == nil && entry < len(menu.entries) {
				if event.Kind == tui.MouseMoved {
					menu.hovered = row.Visible
					return
				}
				menu.selected = entry
				a.menuKey(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyEnter}})
			}
			return
		}
	}
}

// menuChoose runs one entry (App::choose for the menus this board builds).
func (a *boardApp) menuChoose(entry boardMenuEntry) {
	if entry.discover != nil {
		entry.discover(a)
		return
	}
	if entry.manage != nil {
		a.chooseManagement(*entry.manage)
		return
	}
	if entry.flowView != nil {
		a.flow.chooseView(*entry.flowView)
		return
	}
	if entry.each != nil {
		a.chart.restoreControls(a.chart.selection.rangeMinutes, *entry.each)
		return
	}
	if entry.window != nil {
		a.chooseLiveWindow(*entry.window)
		return
	}
	if entry.rowAction != nil {
		a.chooseRowAction(entry)
		return
	}
	if a.destinationChoice(entry) {
		return
	}
	switch id := entry.id; {
	case entry.kind == choiceRule || entry.kind == choiceHeading:
	case strings.HasPrefix(id, "edit-driver-key:"):
		a.editTerminalKey(strings.TrimPrefix(id, "edit-driver-key:"), false)
	case id == "setup-driver-keys":
		a.editTerminalKey("back", true)
	case id == "host-action":
		// Change what z does: the binding editor for the selected occurrence.
		a.loadSettingsJob(nil, true, true)
	case strings.HasPrefix(id, "label:"):
		a.saveMemberLabel(strings.TrimPrefix(id, "label:"))
	case id == "edit-labels":
		a.openLabelEditor()
	case id == "label-new":
		a.newLabelDefinition()
	case strings.HasPrefix(id, "label-field:"):
		a.editLabelField(strings.TrimPrefix(id, "label-field:"))
	case strings.HasPrefix(id, "label-color:"):
		if a.labelDraft != nil {
			a.labelDraft.value.Color = strings.TrimPrefix(id, "label-color:")
			a.labelDraftMenu()
		}
	case id == "label-save" && a.labelDraft != nil:
		a.saveLabelDefinition()
	case strings.HasPrefix(id, "label-move:") && a.labelDraft != nil:
		index, _ := strconv.Atoi(strings.TrimPrefix(id, "label-move:"))
		a.moveLabelDefinition(index)
	case id == "label-delete" && a.labelDraft != nil:
		a.deleteLabelDefinition()
	case strings.HasPrefix(id, "label-definition:"):
		a.openLabelDefinition(strings.TrimPrefix(id, "label-definition:"))
	case id == "range":
		a.openDigestWindow()
	case id == "estimate-basis":
		a.openEstimateBasis()
	case id == "activity-checklist":
		a.openChecklist()
	case strings.HasPrefix(id, "digest-owner:"):
		a.ownerChosen(strings.TrimPrefix(id, "digest-owner:"))
	case strings.HasPrefix(id, "matrix-allow:"):
		a.matrixAllowChosen(strings.TrimPrefix(id, "matrix-allow:"))
	default:
		a.say("This choice is not available in this build yet.")
	}
}

// saveMemberLabel assigns the chosen label to the selected agent, or
// clears it with "", on the lane (app/labels.rs save_member_label).
func (a *boardApp) saveMemberLabel(id string) {
	selected, snapshot := a.workspace.Selected, a.snapshot()
	if selected == nil || selected.Kind != TargetMember || snapshot == nil {
		a.say("Select an agent to label.")
		return
	}
	expected, member := snapshot.Preferences.Labels, selected.Identity
	var label *string
	if id != "" {
		label = &id
	}
	a.submit("Saving label…", func(core *Core) func(a *boardApp) {
		config, err := LoadConfig(core)
		if err == nil {
			err = config.SaveMemberLabel(expected, member, label)
		}
		var preferences OpsPreferences
		if err == nil {
			preferences, err = config.WorkspacePreferences()
		}
		return func(a *boardApp) {
			if err != nil {
				a.notice = &boardNotice{text: err.Message, failed: true}
				return
			}
			a.finishedWorkspacePreferences(preferences, "Label saved.")
		}
	})
}
