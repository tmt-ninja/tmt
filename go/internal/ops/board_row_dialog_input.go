package ops

import "github.com/tmt-ninja/tmt/go/internal/tui"

func (a *boardApp) rowDialogEvent(event tui.Event) {
	d := a.rowTool
	k := event.Key
	width := max(d.hits.Content.Width, 1)
	if d.busy {
		if event.Kind == tui.EventKey && k.Code.Kind == tui.KeyEsc && (d.kind == "view-reply" || d.kind == "update-status" && d.status == nil) {
			a.rowTool = nil
		}
		return
	}
	locked := d.settledAction()
	if event.Kind == tui.EventMouse {
		m := event.Mouse
		point := tui.Position{X: m.Column, Y: m.Row}
		switch {
		case m.Kind == tui.MouseScrollUp:
			k = plainKey(tui.KeyCode{Kind: tui.KeyPageUp})
		case m.Kind == tui.MouseScrollDown:
			k = plainKey(tui.KeyCode{Kind: tui.KeyPageDown})
		case !left(m, tui.MouseDown) || d.hits.Outer.IsEmpty():
			return
		case !d.hits.Outer.Contains(point):
			a.rowTool = nil
			return
		case len(d.hits.Buttons) > 0 && d.hits.Buttons[0] != nil && d.hits.Buttons[0].Contains(point):
			if d.closeOnly() {
				a.rowTool = nil
				return
			}
			if d.kind == "view-reply" {
				a.attachRowReply(d)
				return
			}
			if d.kind == "update-status" {
				a.applyRowStatus(d)
				return
			}
			a.sendRowNote(d)
			return
		case d.hits.Content.Contains(point):
			index := max(d.offset, 0) + int(point.Y-d.hits.Content.Y)
			if d.kind == "update-status" && index < len(d.fields) && d.fields[index] >= 0 {
				d.focus = d.fields[index]
			} else if d.kind == "annotate" {
				d.note.text.Place(width, index, int(point.X-d.hits.Content.X), false)
			}
			return
		default:
			return
		}
	} else if event.Kind == tui.EventPaste {
		if locked || d.result.intent != nil {
			return
		}
		switch {
		case d.kind == "annotate":
			if !d.note.text.Insert(event.Paste, messageLimit) {
				d.notice = "Paste exceeds the draft limit."
			}
			d.note.retainQuoteSources()
		case d.kind == "update-status" && d.focus == 1:
			d.state.Insert(pastedLine(event.Paste), inputLimit)
		case d.kind == "update-status" && d.focus == 2:
			d.reason.Insert(event.Paste, inputLimit)
		}
		return
	} else if event.Kind != tui.EventKey || k.Kind != tui.KeyPress {
		return
	}
	if k.Code.Kind == tui.KeyEsc || k.Code == tui.CharKey('q') && k.Modifiers == 0 && (d.kind == "view-reply" || d.kind == "update-status" && d.focus != 1 && d.focus != 2) {
		if d.selecting {
			d.selecting = false
			d.reader.Key(tui.NewKeyEvent(tui.KeyCode{Kind: tui.KeyHome}, tui.KeyModControl), width, messageLimit)
			return
		}
		a.rowTool = nil
		return
	}
	if d.closeOnly() {
		if k.Code.Kind == tui.KeyEnter {
			a.rowTool = nil
		}
		return
	}
	newline := k.Code.Kind == tui.KeyEnter && k.Modifiers.Contains(tui.KeyModShift) || k.Code == tui.CharKey('n') && k.Modifiers == tui.KeyModControl
	switch d.kind {
	case "view-reply":
		if k.Code == tui.CharKey('a') && k.Modifiers == 0 {
			a.attachRowReply(d)
			return
		}
		if k.Code == tui.CharKey('s') && k.Modifiers == 0 {
			d.selecting = true
			return
		}
		if k.Code == tui.CharKey('a') && k.Modifiers == tui.KeyModControl {
			d.selecting = true
			d.reader.Key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyHome}, Modifiers: tui.KeyModControl}, width, messageLimit)
			k = tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyEnd}, Modifiers: tui.KeyModControl | tui.KeyModShift}
		}
		steps := 1
		switch k.Code.Kind {
		case tui.KeyPageUp, tui.KeyPageDown:
			steps = max(1, int(d.hits.Content.Height)-1)
			if k.Code.Kind == tui.KeyPageUp {
				k.Code.Kind = tui.KeyUp
			} else {
				k.Code.Kind = tui.KeyDown
			}
		case tui.KeyLeft, tui.KeyRight, tui.KeyDown, tui.KeyUp, tui.KeyHome, tui.KeyEnd, tui.KeyCopy, tui.KeySelectAll:
		default:
			return
		}
		if k.Modifiers.Contains(tui.KeyModShift) || k.Code.Kind == tui.KeySelectAll {
			d.selecting = true
		}
		for range steps {
			d.reader.Key(k, width, messageLimit)
		}
	case "annotate":
		switch {
		case newline:
			d.note.text.Insert("\n", messageLimit)
		case k.Code.Kind == tui.KeyEnter:
			a.sendRowNote(d)
		default:
			d.note.text.Key(k, width, messageLimit)
			d.note.retainQuoteSources()
		}
	case "update-status":
		if d.status == nil {
			return
		}
		if k.Code.Kind == tui.KeyPageUp {
			d.offset = max(0, d.offset-5)
			return
		}
		if k.Code.Kind == tui.KeyPageDown {
			d.offset = max(0, d.offset) + 5
			return
		}
		if d.result.intent != nil {
			if k.Code.Kind == tui.KeyEnter {
				a.applyRowStatus(d)
			}
			return
		}
		d.offset = -1
		switch {
		case k.Code.Kind == tui.KeyUp:
			d.focus = max(0, d.focus-1)
		case k.Code.Kind == tui.KeyDown:
			last := 3
			if d.waiting > 0 {
				last++
			}
			d.focus = min(d.focus+1, last)
		case d.focus == 2 && newline:
			d.reason.Insert("\n", inputLimit)
		case k.Code.Kind == tui.KeyEnter:
			switch d.focus {
			case 0:
				d.clear = !d.clear
			case 1:
				d.replace = !d.replace
			case 3:
				a.applyRowStatus(d)
			case 4:
				if a.currentRowDialog(d) {
					a.rowTool = nil
					a.composeMessage()
				}
			}
		case d.focus == 1:
			d.state.Key(k, 65535, inputLimit)
		case d.focus == 2:
			d.reason.Key(k, width, inputLimit)
		}
	}
}
