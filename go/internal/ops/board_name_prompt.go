package ops

import (
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

type boardNamePrompt struct {
	dialog tui.Dialog
	state  tui.DialogState
	hits   tui.DialogHits
	custom tui.Editor
	back   *boardMenu
	submit func(*boardApp, string)
}

func (a *boardApp) promptName(title, hint, value string, submit func(*boardApp, string)) {
	dialog := tui.Dialog{Kind: tui.DialogForm, Placement: tui.PlacementCenter, Title: title, Buttons: []tui.Button{tui.PrimaryButton("Continue"), tui.SecondaryButton("Cancel")}, Hints: hint}
	a.namePrompt = &boardNamePrompt{dialog: dialog, state: tui.NewDialogState([]tui.FieldKind{tui.FieldText}, dialog.Buttons), custom: tui.NewEditor(value), submit: submit}
}

func (a *boardApp) renderNamePrompt(buffer *tui.Buffer, body tui.Rect) {
	m := a.namePrompt
	areas := m.dialog.Areas(body, [2]uint16{min(body.Width, 60), min(body.Height, 7)}, true)
	m.hits = m.dialog.Paint(areas, &m.state, buffer, tui.DialogLook{Theme: a.look.Theme, Depth: a.look.Depth, Active: true, Hovered: &a.pointerCue})
	a.frameDialogCard(buffer, areas, false)
	a.paintPromptField(buffer, areas.Content, &m.custom, m.state.Focus, &m.hits)
}

func (a *boardApp) paintPromptField(buffer *tui.Buffer, field tui.Rect, editor *tui.Editor, focus tui.Focus, hits *tui.DialogHits) {
	if field.IsEmpty() {
		return
	}
	hits.Fields = []tui.Rect{field}
	layout := editor.Layout(field.Width)
	cursor := layout.Paint(buffer, field, layout.Reveal(0, field.Height), editor.Selection(), a.look.role(clistyle.RoleText), a.look.selection())
	if focus.Kind == tui.FocusField && cursor != nil {
		a.inputCaret = cursor
		a.formFocus(buffer, field, field)
	} else if focus.Kind == tui.FocusButtons {
		a.focusButton(buffer, *hits, focus.Index, clistyle.RoleAccent)
	}
}

func placePromptCursor(event tui.MouseEvent, hits tui.DialogHits, editor *tui.Editor) {
	if len(hits.Fields) == 0 || !left(event, tui.MouseDown) && !left(event, tui.MouseDrag) {
		return
	}
	r := hits.Fields[0]
	if r.Contains(tui.Position{X: event.Column, Y: event.Row}) {
		row := editor.Layout(r.Width).Reveal(0, r.Height) + int(event.Row-r.Y)
		editor.Place(r.Width, row, int(event.Column-r.X), event.Kind == tui.MouseDrag)
	}
}

func (a *boardApp) nameEvent(ev tui.Event) {
	m := a.namePrompt
	var in tui.DialogInput
	switch ev.Kind {
	case tui.EventKey:
		in = agentDialogKey(&m.state, m.dialog.Kind, ev.Key, []tui.FieldKind{tui.FieldText}, m.dialog.Buttons, -1)
	case tui.EventMouse:
		in = m.state.Mouse(ev.Mouse, m.hits, m.dialog.Buttons)
		placePromptCursor(ev.Mouse, m.hits, &m.custom)
	case tui.EventPaste:
		m.custom.Insert(singleLine(ev.Paste), 1024)
		return
	}
	switch in.Kind {
	case tui.DialogInputField:
		width := uint16(1)
		if len(m.hits.Fields) > 0 {
			width = m.hits.Fields[0].Width
		}
		m.custom.Key(in.Key, width, 1024)
	case tui.DialogInputChoose:
		a.namePrompt = nil
		if in.Index == 0 {
			m.submit(a, strings.TrimSpace(m.custom.String()))
		} else if m.back != nil {
			a.menu = m.back
		}
	case tui.DialogInputCancel:
		if m.back != nil {
			a.discovery.draft = m
		}
		a.namePrompt = nil
	}
}

func (a *boardApp) openTerminalRename() {
	owner, row := a.selectedTerminal()
	if row == nil || row.ended {
		a.say("Select a live terminal to rename.")
		return
	}
	id, initial := row.id, ""
	if row.name != nil {
		initial = *row.name
	}
	a.promptName("Rename terminal", "Blank restores the default name · 64 bytes", initial, func(a *boardApp, value string) {
		current, r := a.selectedTerminal()
		if current != owner || r == nil || r.id != id || r.ended {
			a.say("The selected terminal changed.")
			return
		}
		task := terminalTask{kind: terminalTaskRename, identity: owner, terminal: id}
		if value != "" {
			name, ok := ptyprotocol.DisplayName(value)
			if !ok || name != value {
				a.say("Use a printable name of at most 64 bytes.")
				return
			}
			task.name = &name
		}
		a.terminals.queued = append(a.terminals.queued, task)
	})
}

func renameTerminal(core *Core, task terminalTask) func(*boardApp) {
	var value any
	if task.name != nil {
		value = *task.name
	}
	result, err := core.APIWithin("terminal.rename", Obj("terminalId", task.terminal, "name", value), terminalActWithin)
	obj, _ := result.(*Object)
	return func(a *boardApp) {
		a.terminals.out = false
		a.terminals.expire(task.identity)
		if err != nil {
			a.say(singleLine(err.Message))
			return
		}
		if obj == nil || obj.Get("terminalId") != task.terminal || !obj.Has("name") || obj.Get("name") != value {
			a.say("Core did not confirm this terminal name.")
			return
		}
		if row := a.terminals.row(task.identity, task.terminal); row != nil && !row.ended {
			row.name = task.name
			a.say("Renamed to " + row.title() + ".")
		}
	}
}
