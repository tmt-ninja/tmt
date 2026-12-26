package ops

import "github.com/tmt-ninja/tmt/go/internal/tui"

// Clicks on the New member and Edit forms (new_member/input.rs and
// edit/mod.rs mouse): a painted field takes focus or opens its list, a
// choice row chooses, and a painted button activates as Enter would.

func (a *boardApp) newMemberMouse(event tui.MouseEvent) {
	c := a.newMember
	if c.edit != nil {
		a.memberEditMouse(event)
		return
	}
	if !left(event, tui.MouseDown) {
		if c.stage == memberStageResult && c.scroll.Input(tui.Event{Kind: tui.EventMouse, Mouse: event}) {
			c.readable = false
		}
		return
	}
	at := tui.Position{X: event.Column, Y: event.Row}
	for _, field := range c.hits.fields {
		if !field.area.Contains(at) {
			continue
		}
		switch field.kind {
		case "host":
			if c.stage == memberStageHosts && c.loaded != nil && field.row < len(c.loaded.hosts) {
				c.draft.set(slotHost, c.loaded.hosts[field.row].Name)
			}
		case "template":
			if c.stage == memberStageTemplate {
				c.focus = 0
				c.template.Place(field.area.Width, field.row+int(event.Row-field.area.Y), int(event.Column-field.area.X), false)
			}
		case "slot":
			c.at = focusSlot(field.slot)
			if field.slot.listed() {
				c.openList(field.slot)
			} else {
				editor := &c.draft.fields[field.slot]
				editor.Place(field.area.Width, editor.Layout(field.area.Width).Cursor[0], int(event.Column-field.area.X), false)
			}
		case "keep":
			c.at, c.draft.saved = focusSlot(slotKeep), field.saved
		case "choice":
			c.choose(field.row)
		case "more":
			c.expand()
		}
		return
	}
	for _, button := range []struct {
		area    *tui.Rect
		control memberControl
	}{{c.hits.first, controlFirst}, {c.hits.discard, controlDiscard}, {c.hits.apply, controlApply}} {
		if button.area != nil && button.area.Contains(at) {
			a.newMemberActivate(button.control)
			return
		}
	}
}

func (a *boardApp) memberEditMouse(event tui.MouseEvent) {
	c := a.newMember
	e := c.edit
	if e.hits.Outer.IsEmpty() {
		return
	}
	defer func() { e.settle(&c.draft) }()
	at := tui.Position{X: event.Column, Y: event.Row}
	if c.list != nil {
		if !left(event, tui.MouseDown) {
			return
		}
		if len(e.hits.Buttons) > 0 && e.hits.Buttons[0] != nil && e.hits.Buttons[0].Contains(at) {
			c.list = nil // Back
			return
		}
		for _, field := range c.hits.fields {
			if field.kind == "choice" && field.area.Contains(at) {
				c.choose(field.row)
				return
			}
		}
		return
	}
	current := e.currentError(a) == ""
	buttons := e.buttons(c, current)
	input := e.dialog.Mouse(event, e.hits, buttons)
	if input.Kind == tui.DialogInputChoose && (input.Index >= len(e.hits.Buttons) || e.hits.Buttons[input.Index] == nil) {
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
			c.scroll.Input(tui.Event{Kind: tui.EventMouse, Mouse: event})
		}
		return
	}
	if left(event, tui.MouseDown) {
		fields := e.fields(&c.draft, c.loaded)
		for i, area := range e.hits.Fields {
			if i >= len(fields) || !area.Contains(at) {
				continue
			}
			switch field := fields[i]; {
			case field.kind == "member" && field.slot.listed():
				c.openList(field.slot)
			case field.kind == "member":
				editor := &c.draft.fields[field.slot]
				editor.Place(area.Width, editor.Layout(area.Width).Cursor[0], int(event.Column-area.X), false)
			case field.kind == "after":
				if event.Column == area.Right()-1 {
					c.openAfterList()
				} else {
					e.after.Place(satSub16(area.Width, 2), 0, int(event.Column-area.X), false)
				}
			case field.kind == "alert":
				e.enabled = !e.enabled
			case field.kind == "hidden":
				e.hidden = !e.hidden
			case field.kind == "context":
				e.cycleContext(&c.draft)
			case field.kind == "place":
				e.cyclePlace()
			case field.kind == "more":
				e.more = !e.more
			}
			return
		}
	}
	if input.Kind == tui.DialogInputChoose {
		a.memberEditChoose(input.Index, current)
	}
}
