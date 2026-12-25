package ops

import (
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The idle-alert editor's opening, input and lane work
// (idle_alert_editor/mod.rs and load.rs).

type idleControlKind int

const (
	idleControlOn idleControlKind = iota
	idleControlAfter
	idleControlPreset
	idleControlSave
	idleControlCancel
	idleControlDiscard
)

type idleControl struct {
	kind idleControlKind
	// index is On(true)=0/Off=1, or the preset.
	index int
}

type idleHit struct {
	area    tui.Rect
	control idleControl
}

// idleSave is a save task's draft.
type idleSave struct {
	config  *Config
	enabled bool
	after   string
}

// unsaved: a loaded editor whose On/Off or After differs from the saved setting.
func (e *idleEditor) unsaved() bool {
	if e.config == nil {
		return false
	}
	saved, err := e.config.IdleAlert(e.name)
	if err != nil {
		return false
	}
	return e.enabled != saved.Enabled || e.after.String() != idleThreshold(saved.After)
}

// buttons is Save and Cancel, then Discard on a reopened draft.
func (e *idleEditor) buttons() int {
	if e.reopened {
		return 3
	}
	return 2
}

func (e *idleEditor) invalidate() {
	e.hits, e.readable = nil, false
}

func (a *boardApp) idleReopenHint() string {
	return a.reopenHint("IdleAlert", "i", "this idle alert", "Idle alert on a squad row")
}

// openIdleAlert opens the editor for room, or the selected row's squad.
func (a *boardApp) openIdleAlert(room *string) {
	if e := a.idleEditor; e != nil && !e.shown {
		e.shown = true
		// A kept draft offers Discard; a save shows its result.
		e.reopened = !e.pending && e.unsaved()
		e.invalidate()
		a.menu = nil
		return
	}
	if a.tab != TabAgents || a.searching || a.overlayOpen() {
		a.say("Close the current input or overlay before opening Idle alert.")
		return
	}
	if !a.selectionVisible() {
		a.say("Select a visible squad or member for Idle alert.")
		return
	}
	snapshot := a.snapshot()
	if snapshot == nil {
		a.say("? Squad observations unavailable.")
		return
	}
	var scope *OpsSquad
	for index, squad := range snapshot.Roster.Squads {
		matches := false
		switch selected := a.workspace.Selected; {
		case room != nil:
			matches = squad.RoomID == *room
		case selected != nil && selected.Kind == TargetSquad:
			matches = squad.RoomID == selected.Room
		case selected != nil && selected.Kind == TargetMember && selected.HasRoom:
			matches = squad.RoomID == selected.Room
		}
		if matches {
			scope = &snapshot.Roster.Squads[index]
			break
		}
	}
	if scope == nil {
		a.say("Common pool has no squad idle-alert setting.")
		return
	}
	if !a.setAsideTalk() {
		a.say("Finish the current field before opening Idle alert.")
		return
	}
	a.idleGeneration++
	a.idleEditor = &idleEditor{owner: a.idleGeneration, room: scope.RoomID, name: scope.Name, pending: true, shown: true, editorWidth: 12}
	a.menu = nil
	a.idleJob(nil)
}

// modalOpen is modal_open: an overlay or the action menu owns input, and
// draws its own key hints.
func (a *boardApp) modalOpen() bool { return a.overlayOpen() || a.menu != nil }

// overlayOpen: a dialog or panel owns input (modal_open without the menu).
func (a *boardApp) overlayOpen() bool {
	return a.rowTool != nil || a.modal || a.namePrompt != nil || a.confirm != nil || a.help != nil || a.settings != nil || a.coreSettings != nil || a.panels != nil || a.themePicker != nil || a.palette != nil || a.labelStudio != nil || a.quotaDetails != nil ||
		a.terminalKeys != nil || a.memberSession != nil || a.form != nil && a.form.shown ||
		a.recovery != nil && a.recovery.active || a.newMember != nil && a.newMember.shown ||
		a.restartBatch != nil || a.idleEditor != nil && a.idleEditor.shown ||
		a.offline.dialog != nil && a.offline.dialog.shown || a.pastePreviewShown() || a.unreadOverlay != nil ||
		a.standalone.shown && a.standalone.page != nil || a.providerAnswer.shown() || a.notesModal() || a.roomChecklistShown() || a.orch.why != nil || a.orch.jobText != nil || a.planFormShown()
}

// idleAlertClose is Esc, Cancel or an outside press. A running save hides
// and keeps going; unsaved changes hide and come back on the next open; a
// load or an editor with nothing unsaved closes.
func (a *boardApp) idleAlertClose() {
	e := a.idleEditor
	if e == nil {
		return
	}
	reopen := a.idleReopenHint()
	saving := e.pending && e.config != nil
	if !e.pending && e.unsaved() {
		e.shown = false
		e.invalidate()
		return
	}
	if !saving {
		a.idleEditor = nil
		return
	}
	e.shown = false
	e.invalidate()
	a.say("⠋ Saving idle alert · " + e.name + ". " + reopen)
}

func idleSwitch(enabled bool) string {
	if enabled {
		return "On"
	}
	return "Off"
}

// Reconcile against the settings that were on screen when Save was chosen.
// Keep comparisons with the draft, even if it is hidden or edited again.
func (e *idleEditor) reconcileIdle(before, current IdleAlert) {
	if e.enabled == before.Enabled {
		e.enabled = current.Enabled
		e.savedAlert = ""
	} else if current.Enabled != before.Enabled {
		e.savedAlert = idleSwitch(current.Enabled)
	}
	if e.after.String() == idleThreshold(before.After) {
		e.after = tui.NewEditor(idleThreshold(current.After))
		e.savedAfter = ""
	} else if current.After != before.After {
		e.savedAfter = idleThreshold(current.After)
	}
}

// idleJob loads the squad's setting, or saves the draft, on the lane.
func (a *boardApp) idleJob(save *idleSave) {
	e := a.idleEditor
	owner, room, name := e.owner, e.room, e.name
	a.submit("", func(core *Core) func(a *boardApp) {
		squad, err := (roomTarget{id: room, name: name}).current(core)
		var config, recovered *Config
		if err != nil && save == nil {
			squad, err = (roomTarget{id: room, name: name}).current(core)
		}
		refresh := ""
		if err == nil {
			if save != nil && squad.Name != name {
				refresh = "Squad renamed. Check the alert before saving."
			} else {
				config, recovered, err = completeIdleAlert(core, squad.Name, save)
				if save == nil && err != nil {
					config, recovered, err = completeIdleAlert(core, squad.Name, nil)
				}
				if save != nil && err != nil && err.Code == "SQUAD_CONFIG_CHANGED" && recovered == nil {
					refresh = "Settings changed. Check the alert before saving."
				}
			}
			if refresh != "" {
				config, _, err = completeIdleAlert(core, squad.Name, nil)
			}
		}
		notice := ""
		if save != nil && err == nil && refresh == "" {
			notice = idleDutyNotice(core, config.idleDuty())
		}
		return func(a *boardApp) {
			editor := a.idleEditor
			if editor == nil || editor.owner != owner {
				return
			}
			if err == nil {
				editor.name = squad.Name
				if refresh != "" {
					before, _ := save.config.IdleAlert(name)
					current, _ := config.IdleAlert(editor.name)
					editor.reconcileIdle(before, current)
					editor.config, editor.pending, editor.notice = config, false, &refresh
					editor.focus, editor.choice = 2, 1
					editor.invalidate()
					a.refreshWanted = true
					if !editor.shown {
						a.say(refresh + " · " + a.idleReopenHint())
					}
					return
				}
			}
			a.finishedIdleAlert(owner, save != nil, config, recovered, err)
			if notice != "" {
				a.say(notice)
			}
		}
	})
}

// completeIdleAlert is load.rs complete.
func completeIdleAlert(core *Core, name string, save *idleSave) (config, recovered *Config, failure *SquadError) {
	if save == nil {
		config, err := LoadConfig(core)
		if err != nil {
			return nil, nil, err
		}
		if _, err := config.IdleAlert(name); err != nil {
			return nil, nil, err
		}
		return config, nil, nil
	}
	// A copy: a refused write leaves the editor's held configuration as read.
	copied := *save.config
	config = &copied
	original, err := config.IdleAlert(name)
	if err != nil {
		return nil, nil, err
	}
	validated, err := config.PreviewSetting(&name, "idle_alert.after", save.after)
	if err != nil {
		return nil, nil, err
	}
	if _, err := validated.PreviewSetting(&name, "idle_alert.enabled", strconv.FormatBool(save.enabled)); err != nil {
		return nil, nil, err
	}
	next, err := validated.IdleAlert(name)
	if err != nil {
		return nil, nil, err
	}
	afterChanged := original.After != next.After
	if afterChanged {
		if _, err := config.SetSetting(&name, "idle_alert.after", save.after); err != nil {
			return nil, nil, err
		}
	}
	if original.Enabled != save.enabled {
		if _, err := config.SetSetting(&name, "idle_alert.enabled", strconv.FormatBool(save.enabled)); err != nil {
			if !afterChanged {
				return nil, nil, err
			}
			message := "After saved, Alert not changed"
			if fresh, readErr := LoadConfig(core); readErr == nil {
				recovered = fresh
			} else {
				recovered = config
				message += ". Current setting unavailable: " + readErr.Message
			}
			return nil, recovered, newError(err.Code, message)
		}
	}
	return config, nil, nil
}

// finishedIdleAlert applies a load or save; a hidden editor's result
// becomes a notice that says how to reopen it.
func (a *boardApp) finishedIdleAlert(owner uint64, saved bool, config, recovered *Config, err *SquadError) {
	refresh := a.finishIdleAlert(owner, saved, config, recovered, err)
	if e := a.idleEditor; e != nil && !e.shown && e.notice != nil {
		a.say(*e.notice + " · " + a.idleReopenHint())
	}
	if refresh {
		a.refreshWanted = true
	}
}

func (a *boardApp) finishIdleAlert(owner uint64, saved bool, config, recovered *Config, err *SquadError) bool {
	e := a.idleEditor
	if e == nil || e.owner != owner {
		return false
	}
	e.pending = false
	if recovered != nil {
		e.config = recovered
		e.savedAlert, e.savedAfter = "", ""
	}
	defer e.invalidate()
	if err != nil {
		text := "✕ Refused · " + err.Message
		e.notice = &text
		return false
	}
	if saved {
		e.config = config
		e.savedAlert, e.savedAfter = "", ""
		text := "✓ Saved · squad idle alert"
		e.notice = &text
		return true
	}
	if setting, err := config.IdleAlert(e.name); err == nil {
		e.enabled = setting.Enabled
		e.after = tui.NewEditor(idleThreshold(setting.After))
		e.config = config
	}
	return false
}

// idleAlertEvent is idle_alert_event: keys, paste and presses while shown.
func (a *boardApp) idleAlertEvent(event tui.Event) {
	e := a.idleEditor
	var action *idleControl
	switch event.Kind {
	case tui.EventKey:
		key := event.Key
		if key.Kind == tui.KeyRelease {
			return
		}
		if key.Code.Kind == tui.KeyEsc {
			a.idleAlertClose()
			return
		}
		if e.pending {
			return
		}
		switch key.Code.Kind {
		case tui.KeyUp:
			e.focus, e.choice = (e.focus+2)%3, 0
		case tui.KeyDown:
			e.focus, e.choice = (e.focus+1)%3, 0
		case tui.KeyLeft, tui.KeyRight:
			back := key.Code.Kind == tui.KeyLeft
			if e.focus < 2 {
				e.notice = nil
			}
			switch e.focus {
			case 0:
				e.enabled = !e.enabled
			case 1:
				step := 1
				if back {
					step = 4
				}
				if e.choice = (e.choice + step) % 5; e.choice > 0 {
					e.after = tui.NewEditor(idlePresets[e.choice-1])
				}
			default:
				n := e.buttons()
				step := 1
				if back {
					step = n - 1
				}
				e.choice = (min(e.choice, n-1) + step) % n
			}
		case tui.KeyEnter:
			control := idleControl{kind: idleControlSave}
			switch {
			case e.focus == 2 && e.choice == 1:
				control.kind = idleControlCancel
			case e.focus == 2 && e.choice == 2:
				control.kind = idleControlDiscard
			}
			action = &control
		default:
			if e.focus == 1 {
				e.choice = 0
				e.after.Key(key, e.editorWidth, 32)
				e.notice = nil
			}
		}
	case tui.EventPaste:
		if !e.pending && e.focus == 1 {
			e.after.Insert(pastedLine(event.Paste), 32)
			e.choice, e.notice = 0, nil
		}
	case tui.EventMouse:
		mouse := event.Mouse
		if e.pending || !left(mouse, tui.MouseDown) {
			break
		}
		at := tui.Position{X: mouse.Column, Y: mouse.Row}
		for _, hit := range e.hits {
			if !hit.area.Contains(at) {
				continue
			}
			if hit.control.kind == idleControlAfter {
				e.after.Place(e.editorWidth, 0, int(satSub16(mouse.Column, satAdd16(hit.area.X, 1))), false)
			}
			control := hit.control
			action = &control
			break
		}
	}
	if action != nil {
		switch action.kind {
		case idleControlCancel:
			a.idleAlertClose()
			return
		case idleControlDiscard:
			a.idleEditor = nil
			return
		case idleControlOn:
			e.notice, e.enabled, e.focus = nil, action.index == 0, 0
		case idleControlAfter:
			e.focus, e.choice = 1, 0
		case idleControlPreset:
			e.notice, e.focus, e.choice = nil, 1, action.index+1
			e.after = tui.NewEditor(idlePresets[action.index])
		case idleControlSave:
			if !e.readable {
				text := "✕ Refused · enlarge to review the whole form."
				e.notice = &text
			} else if _, valid := e.draft(); !valid {
				text := idleInvalid
				if e.config == nil {
					text = "⠋ Loading idle alert…"
				}
				e.notice = &text
			} else {
				var save *idleSave
				if e.config != nil {
					save = &idleSave{config: e.config, enabled: e.enabled, after: e.after.String()}
				}
				e.pending, e.notice = true, nil
				e.invalidate()
				a.idleJob(save)
				return
			}
		}
	}
	e.invalidate()
}

// idleAlertMouse: a press outside the shown editor closes it and is taken.
func (a *boardApp) idleAlertMouse(event tui.MouseEvent) {
	e := a.idleEditor
	if left(event, tui.MouseDown) && e.area != nil && !e.area.Contains(tui.Position{X: event.Column, Y: event.Row}) {
		a.idleAlertClose()
		return
	}
	a.idleAlertEvent(tui.Event{Kind: tui.EventMouse, Mouse: event})
}
