package ops

import (
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The `?` panel's input (help.rs input, app.rs Overlay::Help): Esc, ? or q
// close it; while the keys are read every key scrolls; ↓ past their end
// reaches the settings rows and ↑ on the first row reads again. A value
// row applies and the panel stays.

// openHelp opens the panel unless another dialog is open.
func (a *boardApp) openHelp(settings bool) {
	if a.help == nil && (a.modal || a.newMember != nil && a.newMember.shown || a.switchTool != nil && a.switchTool.shown || a.confirm != nil || a.form != nil && a.form.shown) {
		return
	}
	a.help = newBoardHelp(settings)
}

func (a *boardApp) helpEvent(event tui.Event) {
	h := a.help
	settings := a.helpSettings()
	if event.Kind == tui.EventKey {
		switch code := event.Key.Code; {
		case code.Kind == tui.KeyEsc || code == tui.CharKey('?') || code == tui.CharKey('q'):
			a.help = nil
			return
		}
		first := ""
		for index, row := range settings {
			if !row.divider {
				first = "setting-" + strconv.Itoa(index)
				break
			}
		}
		scroll := &h.ui.list.Scroll
		selected, _ := h.ui.list.Selected()
		toSettings := !h.settings && event.Key.Code.Kind == tui.KeyDown && len(settings) > 0 && scroll.Offset() >= scroll.Limit()
		toReading := h.settings && event.Key.Code.Kind == tui.KeyUp && selected == first
		if toSettings || toReading {
			h.settings, h.ui.listFocus = toSettings, toSettings
			h.ui.frame = nil
			return
		}
	}
	wheel := event.Kind == tui.EventMouse && (event.Mouse.Kind == tui.MouseScrollUp || event.Mouse.Kind == tui.MouseScrollDown)
	if !h.settings && event.Kind == tui.EventKey || wheel {
		if h.ui.list.Scroll.Input(event) {
			h.ui.frame = nil
		}
		return
	}
	input := h.ui.input(event)
	if input == nil || input.Kind != tui.PickerInputEvent || input.Event.Kind != tui.PickerConfirm {
		return
	}
	index, err := strconv.Atoi(strings.TrimPrefix(input.Event.Value, "setting-"))
	if err != nil {
		return
	}
	a.chooseSetting(index)
}

// chooseSetting applies a workspace settings row (app.rs choose).
func (a *boardApp) chooseSetting(index int) {
	snapshot := a.snapshot()
	if snapshot == nil {
		a.say("The workspace has not loaded.")
		return
	}
	next := snapshot.Preferences
	layouts := []OpsLayout{LayoutAuto, LayoutSide, LayoutStack}
	windows := []DigestWindow{DigestDay, DigestWeek, DigestMonth}
	ranges := []TokRange{TokFiveMinutes, TokTenMinutes, TokHour, TokThreeHours, TokSixHours, TokDay, TokWeek}
	switch {
	case index < len(layouts):
		next.Layout = layouts[index]
		a.workspaceSave(next, "")
	case index == len(layouts):
		next.MotionOff = !next.MotionOff
		a.workspaceSave(next, "")
	case index == len(layouts)+1:
		a.changeLiveSetting("board.live_board")
	case index < len(layouts)+2+len(windows):
		a.digestWindow = windows[index-len(layouts)-2]
	case index < len(layouts)+2+len(windows)+len(ranges):
		next.TokRange = ranges[index-len(layouts)-2-len(windows)]
		a.workspaceSave(next, "")
	default:
		entries := a.workspaceSettingEntries()
		label := ""
		if index < len(entries) {
			label = entries[index].label
		}
		switch {
		case label == "Launch templates…":
			if a.openMemberForm(destinationSettings) {
				a.loadMemberForm()
			}
		case label == "Bindings · "+hostActionKey+" presets":
			a.openSettingsJob(nil, true)
		case label == "Theme":
			a.openThemePicker()
		case label == "Actions":
			a.showRowActions()
		case strings.HasPrefix(label, "Squad settings: "):
			if squad := a.workspaceSquad(); squad != nil {
				name := squad.Name
				a.openSettingsJob(&name, false)
			}
		default:
			a.say(strings.TrimSuffix(label, "…") + " opens with its own surface; not available in this build yet.")
		}
	}
}

// workspaceSave writes the workspace preferences on the lane at the
// revision shown.
func (a *boardApp) workspaceSave(next OpsPreferences, saved string) {
	snapshot := a.snapshot()
	if snapshot == nil {
		return
	}
	expected := snapshot.Preferences
	if saved == "" {
		saved = "Workspace preferences saved."
	}
	a.submit("Saving workspace preferences…", func(core *Core) func(a *boardApp) {
		config, err := LoadConfig(core)
		if err == nil {
			err = config.saveWorkspacePreferences(expected, next)
		}
		return func(a *boardApp) {
			if err != nil {
				a.say(err.Message)
				return
			}
			a.finishedWorkspacePreferences(next, saved)
		}
	})
}

// finishedWorkspacePreferences shows the saved preferences; a confirmed
// Hide of the selected squad moves the selection to the row in its place.
func (a *boardApp) finishedWorkspacePreferences(preferences OpsPreferences, message string) {
	snapshot := a.snapshot()
	if snapshot == nil {
		return
	}
	moveFrom := -1
	if target := a.workspace.Selected; target != nil && target.Kind == TargetSquad &&
		!snapshot.Preferences.Hidden[target.Room] && preferences.Hidden[target.Room] && !a.workspace.Visibility.shows(target.Room, preferences) {
		for index, row := range a.rows() {
			if row.Target == *target {
				moveFrom = index
			}
		}
	}
	snapshot.setPreferences(preferences)
	if moveFrom >= 0 {
		rows := a.rows()
		if len(rows) > 0 {
			target := rows[min(moveFrom, len(rows)-1)].Target
			a.workspace.Selected = &target
		} else {
			a.workspace.Selected = nil
		}
	}
	a.say(message)
}
