package ops

import "github.com/tmt-ninja/tmt/go/internal/tui"

// Edit's keys (new_member/edit/mod.rs member_edit_event and its list).
// A confirmed plan runs on the lane.

type editAct int

const (
	editSave editAct = iota
	editDiscard
	editCancel
	editClose
)

// act is the action of the button at index, as buttons orders them.
func (e *memberEdit) act(c *newMemberForm, current bool, index int) (editAct, bool) {
	buttons := e.buttons(c, current)
	if index < 0 || index >= len(buttons) {
		return 0, false
	}
	switch buttons[index].Label {
	case "Save", "Copy command":
		return editSave, true
	case "Discard":
		return editDiscard, true
	case "Close":
		return editClose, true
	}
	return editCancel, true
}

func (e *memberEdit) painted(index int) bool {
	return index < len(e.hits.Buttons) && e.hits.Buttons[index] != nil
}

// memberEditKey is one key for the shown Edit dialog.
func (a *boardApp) memberEditKey(key tui.KeyEvent) {
	c := a.newMember
	e := c.edit
	current := e.currentError(a) == ""
	if c.list != nil {
		a.memberEditListKey(key)
		return
	}
	var fields []editRow
	if c.stage == memberStageForm {
		fields = e.fields(&c.draft, c.loaded)
	}
	kinds := make([]tui.FieldKind, len(fields))
	for index, field := range fields {
		kinds[index] = tui.FieldChoice
		if field.text() {
			kinds[index] = tui.FieldText
		}
	}
	buttons := e.buttons(c, current)
	prior := e.dialog.Focus
	entering := key.Code.Kind == tui.KeyEnter
	nameEnter := entering && key.Modifiers == tui.KeyModNone && prior == (tui.Focus{Kind: tui.FocusField}) && e.rename
	renameEnter := nameEnter && e.renameOnEnter(c, current)
	// A kept multi-field plan always goes to its Save button for explicit review.
	if nameEnter && !renameEnter && c.loaded != nil {
		if plan, problem := e.plan(&c.draft, c.loaded); problem == "" && !plan.empty() {
			for index, button := range buttons {
				if button.Label == "Save" || button.Label == "Copy command" {
					e.dialog.Focus = tui.Focus{Kind: tui.FocusButtons, Index: index}
					return
				}
			}
		}
	}
	if key.Modifiers.Contains(tui.KeyModControl) && prior.Kind == tui.FocusField && prior.Index < len(fields) {
		switch field := fields[prior.Index]; {
		case field.kind == "member" && field.slot == slotName:
			c.draft.fields[slotName].Key(key, c.editorWidth, 1024)
		case field.kind == "after":
			e.after.Key(key, c.editorWidth, 64)
		}
		return
	}
	var input tui.DialogInput
	if renameEnter {
		input = tui.DialogInput{Kind: tui.DialogInputIgnored}
		for index := range buttons {
			if act, ok := e.act(c, current, index); ok && act == editSave && buttons[index].Label == "Save" {
				input = tui.DialogInput{Kind: tui.DialogInputChoose, Index: index}
			}
		}
	} else {
		input = agentDialogKey(&e.dialog, tui.DialogForm, key, kinds, buttons, -1)
	}
	if input.Kind == tui.DialogInputChoose && (prior.Kind != tui.FocusField || renameEnter) && !e.painted(input.Index) {
		return
	}
	if input.Kind == tui.DialogInputCancel {
		a.newMemberClose()
		return
	}
	if c.stage != memberStageForm {
		if c.stage == memberStageResult {
			if act, ok := e.act(c, current, input.Index); input.Kind == tui.DialogInputChoose && ok && act == editClose {
				a.newMemberClose()
				return
			}
			c.scroll.Input(tui.Event{Kind: tui.EventKey, Key: key})
		}
		return
	}
	var field *editRow
	switch {
	case input.Kind == tui.DialogInputField && input.Index < len(fields):
		field = &fields[input.Index]
	case (input.Kind == tui.DialogInputChoose || input.Kind == tui.DialogInputIgnored) && entering && !renameEnter &&
		prior.Kind == tui.FocusField && prior.Index < len(fields):
		// Enter on a field chooses or advances that field; it never invokes Save.
		field = &fields[prior.Index]
	}
	if field != nil {
		horizontal := key.Code.Kind == tui.KeyLeft || key.Code.Kind == tui.KeyRight
		switch {
		case field.kind == "member" && field.slot.listed():
			if entering {
				c.openList(field.slot)
			} else if horizontal {
				c.cycle(field.slot, key.Code.Kind == tui.KeyLeft)
			}
		case field.kind == "member":
			if entering {
				e.dialog.Key(tui.DialogForm, plainKey(tui.KeyCode{Kind: tui.KeyDown}), kinds, buttons)
			} else {
				c.draft.fields[field.slot].Key(key, c.editorWidth, 1024)
			}
		case field.kind == "after":
			if entering {
				c.openAfterList()
			} else {
				e.after.Key(key, c.editorWidth, 64)
			}
		case field.kind == "alert" && (horizontal || entering):
			e.enabled = !e.enabled
		case field.kind == "hidden" && (horizontal || entering):
			e.hidden = !e.hidden
		case field.kind == "more" && (key.Code.Kind == tui.KeyRight || entering):
			// Expanding keeps the focus on this row, which becomes Effort.
			e.more = true
		}
		return
	}
	if input.Kind != tui.DialogInputChoose {
		return
	}
	a.memberEditChoose(input.Index, current)
}

// memberEditChoose runs the button at index: close, discard, or Save's checks.
func (a *boardApp) memberEditChoose(index int, current bool) {
	c := a.newMember
	e := c.edit
	act, _ := e.act(c, current, index)
	switch act {
	case editCancel, editClose:
		a.newMemberClose()
		return
	case editDiscard:
		a.newMember = nil
		return
	}
	if !c.readable || c.loaded == nil {
		return
	}
	plan, problem := e.plan(&c.draft, c.loaded)
	switch {
	case problem != "":
		c.notice = &problem
	case plan.empty():
	case a.workspace.Selected == nil || *a.workspace.Selected != plan.target.selected():
		text := "The selected target changed. Reopen and review before saving."
		c.notice = &text
	case plan.runtime != nil && plan.runtime.outer == nil:
		text := "Copy-only runtime command. Nothing changed; other edits remain unsaved."
		c.notice = &text
		a.copyJob(plan.runtime.copy(), copyDestination)
	default:
		c.stage = memberStageLaunching
		a.applyMemberEdit(plan)
	}
}

// memberEditListKey: an open choice list takes ↑↓, Enter, typing and Esc.
func (a *boardApp) memberEditListKey(key tui.KeyEvent) {
	c := a.newMember
	list := c.list
	count := max(len(c.rows()), 1)
	if dialogTab(key) {
		list.row = nextStop(list.row, count, backTab(key))
		return
	}
	switch key.Code.Kind {
	case tui.KeyEsc:
		c.list = nil
	case tui.KeyUp, tui.KeyDown:
		list.row = nextStop(list.row, count, key.Code.Kind == tui.KeyUp)
	case tui.KeyEnter:
		c.choose(list.row)
	default:
		before := list.filter.String()
		list.filter.Key(key, c.editorWidth, 1024)
		if before != list.filter.String() {
			list.row = 0
		}
	}
}
