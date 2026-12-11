package ops

import (
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The board's confirm dialog (board/confirm.rs): a title, its lines and
// one action with Cancel, Cancel focused first. The confirmed choice joins
// with the action lane.

type boardConfirm struct {
	title       string
	lines       []string
	action      string
	destructive bool
	state       tui.DialogState
}

func confirmButtons(action string, destructive bool) []tui.Button {
	return []tui.Button{tui.PrimaryButton(action).WithDestructive(destructive), tui.SecondaryButton("Cancel")}
}

func (c *boardConfirm) dialog() tui.Dialog {
	hints := ""
	if c.destructive {
		hints = "y delete · Esc cancel"
	}
	return tui.Dialog{Title: c.title, Kind: tui.DialogConfirm, Placement: tui.PlacementCenter, Hints: hints, Buttons: confirmButtons(c.action, c.destructive)}
}

func (a *boardApp) confirmWith(title string, lines []string, action string, destructive bool) {
	a.menu = nil
	a.confirm = &boardConfirm{title: title, lines: lines, action: action, destructive: destructive,
		state: tui.DialogState{Focus: tui.Focus{Kind: tui.FocusButtons, Index: 1}}}
}

func (a *boardApp) renderConfirm(buffer *tui.Buffer, body tui.Rect) {
	c := a.confirm
	if c == nil {
		return
	}
	look := a.look
	full := c.dialog()
	longest := utf8.RuneCountInString(c.title) + 4
	for _, line := range c.lines {
		longest = max(longest, utf8.RuneCountInString(line))
	}
	longest = max(max(longest, int(full.FooterWidth()))+4, 40)
	width := min(longest, int(body.Width))
	var lines []string
	for _, line := range c.lines {
		lines = append(lines, noteWrap(line, max(width-4, 0))...)
	}
	areas := full.Areas(body, [2]uint16{uint16(width), uint16(len(lines) + 4)}, false)
	short := len(lines) > int(areas.Content.Height)
	dialog := full
	if short {
		dialog.Title, dialog.Buttons, dialog.Hints = "Enlarge to review · Esc close", []tui.Button{tui.SecondaryButton("Cancel")}, ""
		lines = nil
	}
	dialog.Paint(areas, &c.state, buffer, tui.DialogLook{Theme: look.Theme, Depth: look.Depth, Active: true})
	content := areas.Content
	for row, line := range lines {
		if row >= int(content.Height) {
			break
		}
		tui.PaintLeft(buffer, tui.NewRect(content.X, content.Y+uint16(row), content.Width, 1), tui.StyledLine(fit(line, int(content.Width)), look.role(clistyle.RoleText)))
	}
}
