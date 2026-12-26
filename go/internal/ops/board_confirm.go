package ops

import (
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The board's confirm dialog (board/confirm.rs): a title, its lines and
// one action with Cancel, Cancel focused first.

type boardConfirm struct {
	title       string
	lines       []string
	action      string
	destructive bool
	// choose applies the action once confirmed.
	choose            func(a *boardApp)
	cancel            func(*boardApp)
	alternative       string
	chooseAlternative func(*boardApp)
	state             tui.DialogState
	hits              tui.DialogHits
	reviewArea        tui.Rect
	// typed: one letter in the chat opened it, which may be the start of a
	// message. Any further letter closes it, also y; the buttons confirm.
	typed bool
}

func confirmButtons(action string, destructive bool) []tui.Button {
	return []tui.Button{tui.PrimaryButton(action).WithDestructive(destructive), tui.SecondaryButton("Cancel")}
}

func (c *boardConfirm) dialog() tui.Dialog {
	hints := "Tab / ←→ choose · Esc cancel"
	if c.destructive {
		hints = "Tab choose · y delete · Esc cancel"
	}
	buttons := confirmButtons(c.action, c.destructive)
	if c.chooseAlternative != nil {
		buttons = append(buttons[:1], tui.SecondaryButton(c.alternative), buttons[1])
	}
	return tui.Dialog{Title: c.title, Kind: tui.DialogConfirm, Placement: tui.PlacementCenter, Hints: hints, Buttons: buttons}
}

// confirmReviewed opens on its action, for a reviewed change the person asked
// for: Enter applies and Esc cancels (confirm.rs confirm_reviewed).
func (a *boardApp) confirmReviewed(title string, lines []string, action string, choose func(a *boardApp)) {
	a.confirmWith(title, lines, action, false, choose)
	a.confirm.state.Focus = tui.Focus{Kind: tui.FocusButtons, Index: 0}
}

func (a *boardApp) confirmWith(title string, lines []string, action string, destructive bool, choose func(a *boardApp)) {
	a.menu = nil
	a.confirm = &boardConfirm{title: title, lines: lines, action: action, destructive: destructive, choose: choose,
		state: tui.DialogState{Focus: tui.Focus{Kind: tui.FocusButtons, Index: 1}}}
}

func (a *boardApp) renderConfirm(buffer *tui.Buffer, body tui.Rect) {
	c := a.confirm
	if c == nil {
		return
	}
	// A guarded binding must be reviewed again after the viewport changes.
	if c.cancel != nil && !c.hits.Outer.IsEmpty() && c.reviewArea != body {
		a.confirm = nil
		c.cancel(a)
		return
	}
	c.reviewArea = body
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
	c.hits = dialog.Paint(areas, &c.state, buffer, tui.DialogLook{Theme: look.Theme, Depth: look.Depth, Active: true, Hovered: &a.pointerCue})
	a.frameDialogCard(buffer, areas, c.destructive)
	if !short {
		role := clistyle.RoleAccent
		if c.state.Focus.Index == 0 && c.destructive {
			role = clistyle.RoleBlocked
		}
		a.focusButton(buffer, c.hits, c.state.Focus.Index, role)
	}
	content := areas.Content
	for row, line := range lines {
		if row >= int(content.Height) {
			break
		}
		tui.PaintLeft(buffer, tui.NewRect(content.X, content.Y+uint16(row), content.Width, 1), tui.StyledLine(fit(line, int(content.Width)), look.role(clistyle.RoleText)))
	}
}

// confirmEvent is confirm.rs confirm_event: n keeps, y chooses like the
// action's button; only a painted action applies.
func (a *boardApp) confirmEvent(key *tui.KeyEvent, mouse *tui.MouseEvent) {
	c := a.confirm
	buttons := c.dialog().Buttons
	cancel := len(buttons) - 1
	var input tui.DialogInput
	if len(c.hits.Buttons) == 1 {
		// A clipped review has a single real action, Cancel.
		buttons = []tui.Button{tui.SecondaryButton("Cancel")}
		cancel = 0
		c.state.Focus = tui.Focus{Kind: tui.FocusButtons}
	}
	if key != nil && c.typed && key.Code.Kind == tui.KeyChar && key.Code.Char != ' ' {
		input = tui.DialogInput{Kind: tui.DialogInputCancel}
	} else if key != nil {
		input = agentDialogKey(&c.state, tui.DialogConfirm, *key, nil, buttons, -1)
		if input.Kind == tui.DialogInputIgnored && key.Code == tui.CharKey('n') {
			input = tui.DialogInput{Kind: tui.DialogInputChoose, Index: cancel}
		} else if input.Kind == tui.DialogInputIgnored && key.Code == tui.CharKey('y') {
			input = tui.DialogInput{Kind: tui.DialogInputChoose, Index: 0}
		}
	} else {
		input = c.state.Mouse(*mouse, c.hits, buttons)
	}
	switch {
	case input.Kind == tui.DialogInputCancel, input.Kind == tui.DialogInputChoose && input.Index == cancel:
		a.confirm = nil
		if c.cancel != nil {
			c.cancel(a)
		}
	case input.Kind == tui.DialogInputChoose:
		// A short terminal paints Cancel alone.
		if len(c.hits.Buttons) != len(buttons) || c.hits.Buttons[input.Index] == nil {
			return
		}
		a.confirm = nil
		if input.Index == 1 && c.chooseAlternative != nil {
			c.chooseAlternative(a)
		} else if c.choose != nil {
			c.choose(a)
		}
	}
}
