package ops

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func (d *rowDialog) paint(b *tui.Buffer, look Look, body tui.Rect) {
	title, button, hint := "Update status", "Apply and notify", "↑↓ field · Enter toggle/apply · PgUp/PgDn · Esc"
	switch d.kind {
	case "annotate":
		title, button, hint = "Note to "+d.to, "Send note", "Enter send · Shift+Enter newline · Esc cancel"
	case "view-reply":
		title, button, hint = "Response", "a Quote", "s select · Shift+arrows · Ctrl+A all · Esc"
	default:
		if d.result.intent != nil {
			button = "Retry notification only"
		}
	}
	title += " · " + d.squad + " / " + d.name
	if !d.target.HasRoom {
		title = "Response · Common pool / " + d.name
		button = "a Quote in Talk"
	}
	if d.busy {
		button = "Working…"
	} else if d.closeOnly() {
		button = "Close"
	}
	dialog := tui.Dialog{Title: singleLine(title), Kind: tui.DialogConfirm, Placement: tui.PlacementCenter, Buttons: []tui.Button{tui.PrimaryButton(button)}, Hints: hint}
	state := tui.DialogState{}
	if d.kind == "update-status" && d.focus == 3 {
		state.Focus = tui.Focus{Kind: tui.FocusButtons}
	}
	area := dialog.Areas(body, [2]uint16{96, 24}, false)
	d.hits = dialog.Paint(area, &state, b, tui.DialogLook{Theme: look.Theme, Depth: look.Depth, Active: true})
	content := area.Content
	if content.IsEmpty() {
		return
	}
	paint := func(y uint16, text string, role clistyle.Role) {
		tui.PaintLeft(b, tui.NewRect(content.X, y, content.Width, 1), tui.StyledLine(fit(text, int(content.Width)), look.role(role)))
	}
	notice := d.notice
	if d.busy {
		notice = "Working…"
	}
	if notice != "" {
		lines := noteWrap(singleLine(notice), int(content.Width))
		n := min(len(lines), max(1, int(content.Height)/3))
		content.Height -= uint16(n)
		for i, line := range lines[:n] {
			paint(content.Bottom()+uint16(i), line, clistyle.RoleWaiting)
		}
	}
	if content.IsEmpty() {
		return
	}
	if d.kind == "update-status" {
		d.paintStatus(content, paint)
		return
	}
	editor := &d.note.text
	if d.kind == "view-reply" {
		editor = &d.reader
	}
	layout := editor.Layout(content.Width)
	base := look.role(clistyle.RoleText)
	d.offset = layout.Reveal(d.offset, content.Height)
	cursor := layout.Paint(b, content, d.offset, editor.Selection(), base, base.WithModifier(tui.ModifierReversed))
	if cursor != nil && (d.kind == "annotate" || d.selecting) {
		if cell := b.At(cursor.X, cursor.Y); cell != nil {
			cell.SetStyle(base.WithModifier(tui.ModifierReversed))
		}
	}
}

func (d *rowDialog) paintStatus(area tui.Rect, paint func(uint16, string, clistyle.Role)) {
	if d.status == nil {
		return
	}
	var lines []string
	d.fields = nil
	add := func(id int, text string) {
		for _, line := range noteWrap(text, max(1, int(area.Width)-2)) {
			lines = append(lines, line)
			d.fields = append(d.fields, id)
		}
	}
	edit := func(id int, e *tui.Editor) string {
		s := e.String()
		if id == d.focus {
			s = s[:e.Cursor()] + "▏" + s[e.Cursor():]
		}
		return singleLine(s)
	}
	if d.waiting > 0 {
		add(-1, fmt.Sprintf("Requires a reply: %d · unchanged by this update", d.waiting))
	}
	for i, selected := range []bool{d.clear, d.replace} {
		mark := "[ ] "
		if selected {
			mark = "[x] "
		}
		label, next := "Clear pending", "(unchanged)"
		if i == 1 {
			label = "Replace state: " + edit(1, &d.state)
		}
		if selected {
			next = "(remove)"
			if i == 1 {
				next = strconv.Quote(d.state.String())
			}
		}
		add(i, mark+label)
		old := "(absent)"
		if value := d.status.raw[i]; value != nil {
			old = strconv.Quote(*value)
			if !validStatusValue(*value) {
				old += " (unsupported value)"
			}
		}
		add(i, "  Old: "+old)
		add(i, "  New: "+next)
	}
	add(2, "Reason: "+edit(2, &d.reason))
	add(3, "Notify "+d.name+" about actual changes only")
	if d.waiting > 0 && d.result.intent == nil && !d.result.unknown {
		add(4, "Message member")
	}
	if d.offset < 0 {
		d.offset = 0
		for i, field := range d.fields {
			if field == d.focus && (d.focus != 1 && d.focus != 2 || strings.Contains(lines[i], "▏")) {
				d.offset = i
				break
			}
		}
	}
	d.offset = min(d.offset, max(0, len(lines)-int(area.Height)))
	for i := d.offset; i < min(len(lines), d.offset+int(area.Height)); i++ {
		role := clistyle.RoleText
		if d.fields[i] == d.focus {
			role = clistyle.RoleAccent
			if i == d.offset || d.fields[i-1] != d.focus {
				lines[i] = "› " + lines[i]
			}
		}
		paint(area.Y+uint16(i-d.offset), lines[i], role)
	}
}
