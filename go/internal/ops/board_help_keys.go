package ops

import "github.com/tmt-ninja/tmt/go/internal/tui"

// helpKey: this key is bound to Help here.
func (a *boardApp) helpKey(event string) bool {
	action := a.bindings()[event]
	return action != nil && uiIs(action, "Help")
}

// openHelp opens the panel unless another dialog is open.
func (a *boardApp) openHelp(settings bool) {
	if a.help == nil && (a.modal || a.newMember != nil && a.newMember.shown || a.restartBatch != nil || a.confirm != nil || a.form != nil && a.form.shown) {
		return
	}
	a.help = newBoardHelp(settings)
}

func (a *boardApp) helpEvent(event tui.Event) {
	h := a.help
	if h.hosts != nil {
		a.hostsEvent(h.hosts, event)
		return
	}
	ui := h.choices
	if h.settings && event.Kind == tui.EventKey && len(ui.list.Rows()) == 0 {
		a.reconcileWorkspaceSettings()
	}
	selected, _ := ui.list.Selected()
	closePanel := func() {
		if selected != "" {
			a.lastSetting = selected
		}
		a.help = nil
	}
	if event.Kind == tui.EventKey {
		key := event.Key
		switch {
		case key.Code.Kind == tui.KeyEsc || key.Code == tui.CharKey('?') || key.Code == tui.CharKey('q'):
			closePanel()
			return
		case dialogTab(key) && (h.settings || a.snapshot() != nil):
			ui.frame = nil
			h.settings = !h.settings
			return
		case !h.settings && key.Code.Kind == tui.KeyDown && a.snapshot() != nil && h.ui.list.Scroll.Offset() >= h.ui.list.Scroll.Limit():
			h.settings = true
			return
		case h.settings && key.Code.Kind == tui.KeyUp && selected == "tmt":
			ui.frame = nil
			h.settings = false
			return
		case h.settings && key.Code == tui.CharKey(' ') && key.Modifiers == 0 && (selected == "motion" || selected == "live"):
			a.chooseSetting(selected)
			return
		}
	}
	if !h.settings {
		if h.ui.list.Scroll.Input(event) {
			h.ui.frame = nil
		}
		return
	}
	if event.Kind == tui.EventMouse && left(event.Mouse, tui.MouseDown) {
		at := tui.Position{X: event.Mouse.Column, Y: event.Mouse.Row}
		if outer := ui.outer(); outer != nil && !outer.Contains(at) {
			closePanel()
			return
		}
		if id := ui.press(at); id != "" {
			a.chooseSetting(id)
		}
		return
	}
	if input := ui.input(event); input != nil && input.Kind == tui.PickerInputEvent && input.Event.Kind == tui.PickerConfirm {
		a.chooseSetting(input.Event.Value)
	}
}

func (a *boardApp) chooseSetting(id string) {
	snapshot := a.snapshot()
	if snapshot == nil {
		a.say("The workspace has not loaded.")
		return
	}
	a.lastSetting = id
	switch id {
	case "tmt":
		a.openCoreSettings()
	case "layout":
		a.openWorkspaceLayout()
	case "motion":
		next := snapshot.Preferences
		next.MotionOff = !next.MotionOff
		a.workspaceSave(next, "Motion saved.")
	case "live":
		a.changeLiveSetting("board.live_board")
	case "range":
		a.openDigestWindow()
	case "hosts":
		a.help.hosts = &hostsPanel{}
		a.readHosts(a.help.hosts)
	case "launch":
		if a.openMemberForm(destinationSettings) {
			a.loadMemberForm()
		}
	case "bindings":
		a.openSettingsJob(nil, true)
	case "terminal":
		if a.driverKeys != nil {
			a.showDriverKeys()
		}
	case "panels":
		if a.tab == TabAgents || a.tab == TabActivity {
			a.openPanels()
		}
	case "theme":
		a.openThemePicker()
	case "actions":
		a.showRowActions()
	default:
		if squad := a.workspaceSquad(); squad != nil && id == "squad:"+squad.RoomID {
			name := squad.Name
			a.openSettingsJob(&name, false)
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
