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
		for next := at + direction; next >= 0 && next < len(m.entries); next += direction {
			if kind := m.entries[next].kind; kind != choiceRule && kind != choiceHeading {
				at = next
				break
			}
		}
	}
	m.selected = at
}

func (a *boardApp) menuKey(key tui.KeyEvent) {
	menu := a.menu
	var chosen *boardMenuEntry
	switch code := key.Code; {
	case code == tui.CharKey('z') && menu.anchor != nil:
		for index := range menu.entries {
			if menu.entries[index].key == hostActionKey {
				chosen = &menu.entries[index]
			}
		}
	case code.Kind == tui.KeyEsc || code == tui.CharKey('q'):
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
	a.menu = nil
	if chosen != nil {
		a.menuChoose(*chosen)
	}
}

func (a *boardApp) menuMouse(event tui.MouseEvent) {
	menu := a.menu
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
	case tui.MouseDown:
		if event.Button != tui.MouseLeft {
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
				menu.selected = entry
				a.menuKey(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyEnter}})
			}
			return
		}
	}
}

// menuChoose runs one entry (App::choose for the menus this board builds).
func (a *boardApp) menuChoose(entry boardMenuEntry) {
	switch id := entry.id; {
	case entry.kind == choiceRule || entry.kind == choiceHeading:
	case strings.HasPrefix(id, "edit-driver-key:"):
		a.editTerminalKey(strings.TrimPrefix(id, "edit-driver-key:"), false)
	case id == "setup-driver-keys":
		a.editTerminalKey("back", true)
	case id == "host-action":
		// Change what z does: the binding editor for the selected occurrence.
		a.openSettingsJob(nil, true)
	case id == "edit-labels":
		a.openLabelEditor()
	case strings.HasPrefix(id, "label-definition:"):
		a.openLabelDefinition(strings.TrimPrefix(id, "label-definition:"))
	default:
		a.say("This choice is not available in this build yet.")
	}
}
