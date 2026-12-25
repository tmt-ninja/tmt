package ops

import (
	"reflect"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The terminal keys form's input, save and the driver key reads
// (terminal_keys.rs Form::event and save, App::edit_terminal_key,
// hide_terminal_keys, terminal_keys_event and terminal_key_saved).

type keysEffect int

const (
	keysNone keysEffect = iota
	keysClose
	keysCopy
	keysRefresh
	keysSave
	keysOverview
)

// save is the reviewed key change, or why it cannot be saved.
func (f *terminalKeysForm) save() (*driverKeySave, string) {
	action := KeyAction{Kind: KeyGoToBoard}
	switch f.action {
	case 1:
		action.Kind = KeyBack
	case 2:
		action.Kind = KeyPopup
	case 3:
		argv, ok := shellWords(f.custom.String())
		if !ok || len(argv) == 0 {
			return nil, "Enter a command with valid quoting."
		}
		action = KeyAction{Kind: KeyCommand, Command: argv}
	case 4:
		action.Kind = KeySplit
	case 5:
		action.Kind = KeyLead
	}
	var binding *DriverKey
	switch {
	case f.page == keysJump && f.returnChoice == 0:
		binding = &DriverKey{Key: "G", Prefix: true, Action: KeyAction{Kind: KeyGoToBoard}}
	case f.page == keysJump && f.returnChoice == 1:
		binding = &DriverKey{Key: "M-g", Action: KeyAction{Kind: KeyGoToBoard}}
	case f.page == keysJump && f.returnChoice == 3:
	case f.page == keysJump && f.returnChoice == 2 && strings.TrimSpace(f.chord.String()) == "":
		return nil, "Enter a custom key or choose None."
	default:
		if chord := strings.TrimSpace(f.chord.String()); chord != "" {
			binding = &DriverKey{Key: chord, Prefix: f.prefix, Action: action}
		}
	}
	var jump *string
	if f.page == keysJump && f.jumpChanged {
		text := [...]string{"jump", "swap right", "inspect"}[min(f.jump, 2)]
		if f.jump >= 3 {
			text = "run " + strings.TrimSpace(f.command.String())
			if _, problem := ParseAction(text); problem != "" {
				return nil, problem
			}
		}
		jump = &text
	}
	f.waiting = true
	return &driverKeySave{driver: f.driver, slot: f.slot, binding: binding, before: f.before, jump: jump}, ""
}

func (f *terminalKeysForm) event(event tui.Event) (keysEffect, *driverKeySave, string) {
	dialog := f.dialog()
	var kinds []tui.FieldKind
	fields := f.fields()
	for _, field := range fields {
		kinds = append(kinds, field.kind)
	}
	input := tui.DialogInput{Kind: tui.DialogInputIgnored}
	switch event.Kind {
	case tui.EventKey:
		radio := -1
		if f.returnPicker() {
			radio = f.returnChoice
		}
		if f.page == keysJump {
			radio = f.jump
		}
		input = agentDialogKey(&f.state, dialog.Kind, event.Key, kinds, dialog.Buttons, radio)
	case tui.EventMouse:
		input = f.state.Mouse(event.Mouse, f.hits, dialog.Buttons)
		if left(event.Mouse, tui.MouseDown) || left(event.Mouse, tui.MouseDrag) {
			i := f.state.Focus.Index
			if f.state.Focus.Kind == tui.FocusField && i >= 0 && i < len(kinds) && kinds[i] == tui.FieldText && i < len(f.hits.Fields) {
				editor, area := f.editorAt(i, f.hits.Fields[i])
				if area.Contains(tui.Position{X: event.Mouse.Column, Y: event.Mouse.Row}) {
					editor.Place(area.Width, editor.Layout(area.Width).Cursor[0], int(event.Mouse.Column-area.X), event.Mouse.Kind == tui.MouseDrag)
				}
			}
		}
		if left(event.Mouse, tui.MouseDown) && f.page == keysReturn {
			for i, r := range f.hits.Fields {
				if !r.Contains(tui.Position{X: event.Mouse.Column, Y: event.Mouse.Row}) || i >= len(kinds) || kinds[i] != tui.FieldChoice || (f.returnPicker() && i < 4) {
					continue
				}
				direction := tui.KeyRight
				// The chevrons wrap the value, not the full row.
				text := fields[i].text
				before, after, _ := strings.Cut(text, "‹")
				value, _, _ := strings.Cut(after, "›")
				mid := 2 + clistyle.DisplayWidth(before) + 1 + clistyle.DisplayWidth(value)/2
				if int(event.Mouse.Column-r.X) < mid {
					direction = tui.KeyLeft
				}
				input = tui.DialogInput{Kind: tui.DialogInputField, Index: i, Key: plainKey(tui.KeyCode{Kind: direction})}
			}
		}
	}
	step := func(left bool, at, length int) int {
		if left {
			return max(at-1, 0)
		}
		return min(at+1, length-1)
	}
	key := input.Key
	focusField := func(index int) { f.state.Focus = tui.Focus{Kind: tui.FocusField, Index: index} }
	switch input.Kind {
	case tui.DialogInputCancel:
		if f.page == keysJump && event.Kind == tui.EventKey && event.Key.Code.Kind == tui.KeyEsc {
			f.page = keysReturn
			focusField(f.returnChoice)
			return keysNone, nil, ""
		}
		return keysClose, nil, ""
	case tui.DialogInputChoose:
		switch {
		case f.page == keysInstructions && input.Index == 0:
			return keysClose, nil, ""
		case f.page == keysInstructions && input.Index == 1:
			return keysCopy, nil, ""
		case input.Index == 0 && f.guide && f.page == keysReturn && f.driver != KeyHosted:
			f.page = keysJump
			focusField(f.jump)
		case input.Index == 0 && !f.waiting:
			save, problem := f.save()
			if problem != "" {
				return keysNone, nil, problem
			}
			return keysSave, save, ""
		case input.Index == 2 && f.page == keysReturn && !f.waiting:
			return keysOverview, nil, ""
		case input.Index == 1 && f.page == keysJump:
			f.page = keysReturn
			focusField(f.returnChoice)
		case input.Index == 1:
			return keysClose, nil, ""
		}
	case tui.DialogInputContent:
		switch {
		case key.Code == tui.CharKey('c'):
			return keysCopy, nil, ""
		case key.Code == tui.CharKey('r'):
			return keysRefresh, nil, ""
		case f.page == keysInstructions:
			switch key.Code.Kind {
			case tui.KeyUp:
				f.instructionsTop = max(f.instructionsTop-1, 0)
			case tui.KeyDown:
				area := f.hits.Content
				lines := noteWrap(f.instructions, max(int(area.Width), 1))
				f.instructionsTop = min(f.instructionsTop+1, max(len(lines)-int(area.Height), 0))
			case tui.KeyLeft, tui.KeyRight:
				if f.state.Focus.Kind == tui.FocusButtons {
					f.state.Focus.Index = step(key.Code.Kind == tui.KeyLeft, f.state.Focus.Index, len(dialog.Buttons))
				}
			case tui.KeyEnter:
				if f.state.Focus == (tui.Focus{Kind: tui.FocusButtons, Index: 1}) {
					return keysCopy, nil, ""
				}
				return keysClose, nil, ""
			}
		}
	case tui.DialogInputMoved:
		if f.state.Focus.Kind == tui.FocusField && f.state.Focus.Index <= 3 {
			index := f.state.Focus.Index
			if f.page == keysJump {
				f.jumpChanged = f.jumpChanged || f.jump != index
				f.jump = index
			} else if f.returnPicker() {
				f.returnChoice = index
			}
		}
	case tui.DialogInputField:
		index := input.Index
		switch {
		case f.page == keysJump:
			if f.state.Focus == (tui.Focus{Kind: tui.FocusField, Index: 4}) {
				f.command.Key(key, 60, 1024)
				f.jumpChanged = true
			}
		case index == 2 && f.returnPicker() && key.Code.Kind == tui.KeyRight:
			focusField(4)
		default:
			offset := 0
			if f.returnPicker() {
				offset = 4
			}
			if index < offset {
				break
			}
			switch index -= offset; {
			case index == 0:
				f.chord.Key(key, 30, 24)
			case index == 1 && f.driver != KeyHosted:
				f.prefix = !f.prefix
			case index == len(kinds)-offset-1 && f.action == 3:
				f.custom.Key(key, 60, 1024)
			default:
				f.action = step(key.Code.Kind == tui.KeyLeft, f.action, len(f.choices()))
			}
		}
	}
	return keysNone, nil, ""
}

// editTerminalKey opens the slot's form, or its kept draft when the keys
// did not change under it.
func (a *boardApp) editTerminalKey(slot string, guide bool) {
	keys := a.driverKeys
	if keys == nil {
		return
	}
	draft := a.terminalKeysDraft
	a.terminalKeysDraft = nil
	if draft != nil && draft.driver == keys.Driver && (draft.slot == slot || draft.page == keysInstructions) &&
		(draft.guide == guide || draft.page == keysInstructions) &&
		(sameDriverKeys(draft.before, keys.Settings) || draft.waiting || draft.page == keysInstructions) {
		a.terminalKeys = draft
		return
	}
	a.terminalKeys = newTerminalKeysForm(keys, slot, guide)
}

func sameDriverKeys(a, b DriverKeys) bool { return reflect.DeepEqual(a, b) }

// hideTerminalKeys closes the form, keeping an unfinished one as a draft.
func (a *boardApp) hideTerminalKeys() {
	form := a.terminalKeys
	a.terminalKeys = nil
	if form == nil || form.page == keysInstructions {
		return
	}
	a.terminalKeysDraft = form
	if form.waiting {
		a.notice = &boardNotice{text: "Saving terminal keys…"}
	}
}

func (a *boardApp) terminalKeysEvent(event tui.Event) {
	form := a.terminalKeys
	effect, save, problem := form.event(event)
	switch {
	case problem != "":
		a.say(problem)
	case effect == keysOverview:
		a.hideTerminalKeys()
		anchor := form.hits.Outer
		anchor.Height = 1
		if a.driverChipArea != nil {
			anchor = *a.driverChipArea
		}
		a.allDriverKeys(anchor)
	case effect == keysClose:
		a.hideTerminalKeys()
	case effect == keysCopy:
		a.copyJob(form.instructions, copyDestination)
	case effect == keysRefresh:
		a.readDriverKeys()
	case effect == keysSave:
		a.submit("Saving the key…", func(core *Core) func(a *boardApp) {
			instructions, err := saveDriverKey(core, *save)
			return func(a *boardApp) {
				a.terminalKeySaved(instructions, err)
				a.readDriverKeys()
			}
		})
	}
}

// terminalKeySaved shows the finish instructions, closes a finished form,
// or reports why the save failed.
func (a *boardApp) terminalKeySaved(instructions *string, err *SquadError) {
	pending := &a.terminalKeysDraft
	if a.terminalKeys != nil && a.terminalKeys.waiting {
		pending = &a.terminalKeys
	}
	form := *pending
	if form == nil || !form.waiting {
		return
	}
	form.waiting = false
	switch {
	case err != nil:
		a.notice = &boardNotice{text: err.Message, failed: true}
	case instructions != nil:
		form.instructions, form.instructionsTop, form.page = *instructions, 0, keysInstructions
		form.state.Focus = tui.Focus{Kind: tui.FocusButtons}
	default:
		*pending = nil
	}
}

// readDriverKeys reads what the driver's keys are now; the first read
// opens the first-run guide when it is due and nothing else is open.
func (a *boardApp) readDriverKeys() {
	driver := keyDriverOf(a.driver)
	a.submit("", func(core *Core) func(a *boardApp) {
		status, err := observeDriver(core, driver)
		return func(a *boardApp) {
			if err != nil {
				a.notice = &boardNotice{text: err.Message, failed: true}
				return
			}
			first := a.driverKeys == nil
			a.driverKeys = status
			if menu := a.menu; menu != nil && menu.title == "Terminal keys" && menu.anchor != nil {
				// The open keys menu shows what the read found.
				a.openDriverKeys(*menu.anchor)
			} else if first && status.ShowGuide && !a.overlayOpen() && a.menu == nil {
				a.editTerminalKey("back", true)
				a.openedItself()
			}
		}
	})
}

func keyDriverOf(table string) KeyDriver {
	switch table {
	case "tmux":
		return KeyTmux
	case "herdr":
		return KeyHerdr
	}
	return KeyHosted
}
