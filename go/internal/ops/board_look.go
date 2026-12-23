package ops

import (
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The board's look and shared text helpers (look.rs, notes.rs, view.rs fit,
// section_rule.rs, keycap.rs).

// Look is a theme at the terminal's depth.
type Look struct {
	Theme clistyle.Theme
	Depth clistyle.Depth
}

func (l Look) role(role clistyle.Role) tui.Style { return tui.ScreenStyle(l.Theme, role, l.Depth) }

// The canvas and translucent effects must use the same paper color.
func (l Look) canvas() (tui.Color, bool) {
	if l.Depth != clistyle.TrueColor || l.Theme == (clistyle.Theme{Base: l.Theme.Base}) {
		return tui.ResetColor, false
	}
	track, text := l.role(clistyle.RoleTrack).Bg, l.role(clistyle.RoleText).Fg
	if track.Kind != tui.ColorRGB || text.Kind != tui.ColorRGB {
		return tui.ResetColor, false
	}
	base := 0
	if l.Theme.Base == clistyle.ThemeLight {
		base = 255
	}
	tone := func(c uint8) uint8 { return uint8((int(c)*11 + base*9) / 20) }
	return tui.RGBColor(tone(track.R), tone(track.G), tone(track.B)), true
}

// Derive a quieter surface from the palette's track. Paint only the reset
// background of a custom true-color board. Explicit highlights, artwork
// and the terminal emulators retain their own backgrounds.
func (l Look) fillCanvas(buffer *tui.Buffer) {
	paper, ok := l.canvas()
	if !ok {
		return
	}
	text := l.role(clistyle.RoleText).Fg
	for i := range buffer.Content {
		c := &buffer.Content[i]
		if c.Bg == tui.ResetColor {
			c.Bg = paper
		}
		// A default-ink value on a tinted row must follow a light
		// palette, even if the host terminal is dark (and vice versa).
		if c.Fg == tui.ResetColor && c.Symbol != " " {
			c.Fg = text
		}
	}
}

func fieldDialogAreas(dialog tui.Dialog, body tui.Rect, demand [2]uint16, rows int) tui.ModalAreas {
	areas := dialog.Areas(body, demand, true)
	// Spend the vertical margins on fields before scrolling. Keep the
	// normal dialog width, even on a wide, short board.
	if int(areas.Content.Height) < rows {
		dialog.Placement = tui.PlacementBody
		body.X, body.Width = areas.Outer.X, areas.Outer.Width
		areas = dialog.Areas(body, [2]uint16{}, true)
	}
	dialog.Hints = ""
	if areas.Content.IsEmpty() || areas.Footer.Width < dialog.FooterWidth() {
		return tui.ModalAreas{}
	}
	return areas
}

func formPosition(prefix, position string, width uint16) string {
	if clistyle.DisplayWidth(prefix+position) > int(width) {
		position, _, _ = strings.Cut(position, " · ")
	}
	if clistyle.DisplayWidth(prefix+position) > int(width) {
		return position
	}
	return prefix + position
}

func (a *boardApp) fieldWindow(b *tui.Buffer, content, position tui.Rect, scroll *tui.ScrollState, focus tui.Focus, count int) int {
	var selected *tui.LineRange
	if focus.Kind == tui.FocusField {
		selected = &tui.LineRange{Start: focus.Index, End: focus.Index + 1}
	}
	scroll.Update(content, count, selected)
	if span, ok := scroll.OverflowPosition(); ok {
		note := formPosition("Fields ", span, position.Width)
		tui.PaintLeft(b, position, tui.StyledLine(note+" ", a.role(clistyle.RoleMuted)))
	}
	return scroll.Offset()
}

// trimCaretWrap keeps the last full row visible in a single-line field.
// A wrap added for the caret starts at the previous row's end. A real
// trailing newline consumes bytes and stays visible.
func trimCaretWrap(layout tui.EditorLayout, width uint16) tui.EditorLayout {
	lines := *layout.Lines
	if last := len(lines) - 1; last > 0 && len(lines[last].Cells) == 0 && lines[last].Start == lines[last-1].End {
		lines = lines[:last]
		layout.Lines = &lines
		if layout.Cursor[0] == last {
			layout.Cursor = [2]int{last - 1, int(width)}
		}
	}
	return layout
}

// selection keeps the row's foreground under the selection background; a
// terminal without background colors reverses instead.
func (l Look) selection() tui.Style {
	style := l.role(clistyle.RoleText).Patch(l.role(clistyle.RoleSelection))
	if !style.HasBg {
		return style.WithModifier(tui.ModifierReversed)
	}
	return style
}

// keycap is a key's padded cap.
func (l Look) keycap(selected bool) tui.Style {
	if l.Depth == clistyle.NoColor {
		return tui.NewStyle().WithModifier(tui.ModifierBold | tui.ModifierReversed).WithoutModifier(tui.ModifierDim)
	}
	role := clistyle.RoleKeycap
	if selected {
		role = clistyle.RoleKeycapSelected
	}
	style := tui.ScreenFill(l.Theme, role, l.Depth, tui.FillSolid)
	if !style.HasFg && style.HasBg {
		style = style.WithFg(tui.WhiteColor)
	}
	if style.HasBg {
		style = style.WithoutModifier(tui.ModifierReversed)
	}
	return style.WithModifier(tui.ModifierBold).WithoutModifier(tui.ModifierDim)
}

// sanitize keeps only displayable text.
func sanitize(text string) string { return ptyprotocol.SanitizeOutput([]byte(text)) }

var singleLineReplacer = strings.NewReplacer("\n", " ", "\u2028", " ", "\u2029", " ")

var pastedBreaks = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ", "\u2028", " ", "\u2029", " ")

// pastedLine is pasted text for a one-line field: a copied name often ends in a
// line break, which goes; breaks and tabs inside become one space each.
func pastedLine(text string) string {
	const breaks = "\t\r\n\u2028\u2029"
	if end := strings.TrimRight(text, " "+breaks); strings.ContainsAny(text[len(end):], breaks) {
		text = end
	}
	return sanitize(pastedBreaks.Replace(text))
}

// singleLine sanitizes a label onto one display row.
func singleLine(text string) string {
	// Plain printable ASCII is already a safe single line. Roster names
	// repeat across the graph, hit targets, route legend and heat map.
	for i := 0; i < len(text); i++ {
		if text[i] < ' ' || text[i] > '~' {
			return singleLineReplacer.Replace(sanitize(text))
		}
	}
	return text
}

// fit truncates text to width display cells.
func fit(text string, width int) string {
	return tui.FitLine(text, uint16(min(width, 65535)), tui.TruncateFlow(), clistyle.AlignLeft)
}

// plainRule is a dim section rule, titled when title is set.
func plainRule(title string, width int) string {
	title = singleLine(title)
	if title == "" {
		return strings.Repeat("─", width)
	}
	heading := "── " + title + " "
	tail := max(width-clistyle.DisplayWidth(heading), 0)
	return fit(heading+strings.Repeat("─", tail), width)
}

// keycapSpan is " key " in the keycap style.
func keycapSpan(key string, selected bool, look Look) tui.Span {
	return tui.StyledSpan(" "+singleLine(key)+" ", look.keycap(selected))
}

// keycapLabel is an optional keycap, a space and the label.
func keycapLabel(key *string, label string, selected bool, look Look) tui.Line {
	var spans []tui.Span
	if key != nil {
		spans = append(spans, keycapSpan(*key, selected, look), tui.RawSpan(" "))
	}
	return tui.LineFromSpans(append(spans, tui.RawSpan(singleLine(label)))...)
}

// The same focus rail and footer divider frame editable and destructive forms.
func (a *boardApp) formFocus(b *tui.Buffer, row, value tui.Rect) {
	if row.IsEmpty() {
		return
	}
	if row.X > b.Area.X {
		tui.PaintLeft(b, tui.NewRect(row.X-1, row.Y, 1, 1), tui.StyledLine("▌", a.role(clistyle.RoleAccent)))
	}
	b.SetStyle(row, tui.NewStyle().WithModifier(tui.ModifierBold))
	if a.look.selection().HasBg {
		b.SetStyle(value, a.look.focusStyle())
	}
}

func (a *boardApp) frameDialogCard(b *tui.Buffer, areas tui.ModalAreas, danger bool) {
	r := areas.Outer.Intersect(b.Area)
	if r.Width < 5 || r.Height < 4 {
		return
	}
	role := clistyle.RoleAccent
	if danger {
		role = clistyle.RoleBlocked
	}
	ink := a.role(role).WithModifier(tui.ModifierBold)
	for _, c := range []struct {
		x, y   uint16
		symbol string
	}{
		{r.X, r.Y, "╭"}, {r.Right() - 1, r.Y, "╮"}, {r.X, r.Bottom() - 1, "╰"}, {r.Right() - 1, r.Bottom() - 1, "╯"},
	} {
		b.At(c.x, c.y).SetSymbol(c.symbol)
	}
	b.SetStyle(tui.NewRect(r.X, r.Y, r.Width, 1), ink)
	if r.Right() < b.Area.Right() {
		b.SetStyle(tui.NewRect(r.Right(), r.Y+1, 1, r.Height-1), tui.NewStyle().WithModifier(tui.ModifierDim))
	}
	if r.Bottom() < b.Area.Bottom() {
		b.SetStyle(tui.NewRect(r.X+1, r.Bottom(), r.Width-1, 1), tui.NewStyle().WithModifier(tui.ModifierDim))
	}
	if !areas.Position.IsEmpty() {
		tui.PaintLeft(b, areas.Position, tui.StyledLine(strings.Repeat("─", int(areas.Position.Width)), a.role(clistyle.RoleDim)))
	}
}

// Mix only colors owned by this theme. Terminal palettes keep their own
// selection and reverse-video behavior.
func (l Look) wash(role clistyle.Role, percent int) tui.Style {
	base := tui.ScreenFill(l.Theme, clistyle.RoleTrack, l.Depth, tui.FillSolid).Bg
	ink := l.role(role).Fg
	if l.Depth != clistyle.TrueColor || base.Kind != tui.ColorRGB || ink.Kind != tui.ColorRGB {
		return tui.NewStyle()
	}
	mix := func(x, y uint8) uint8 { return uint8((int(x)*(100-percent) + int(y)*percent) / 100) }
	return tui.NewStyle().WithBg(tui.RGBColor(mix(base.R, ink.R), mix(base.G, ink.G), mix(base.B, ink.B)))
}

func (l Look) focusStyle() tui.Style {
	if fill := l.wash(clistyle.RoleAccent, 26); fill.HasBg {
		return l.role(clistyle.RoleText).Patch(fill).WithModifier(tui.ModifierBold)
	}
	return l.selection().WithModifier(tui.ModifierBold)
}

// Only tint neutral backgrounds. An assigned label or a warning chip
// retains its own contrasting foreground and background, even on hover.
func (l Look) tintRow(b *tui.Buffer, rect tui.Rect, fill tui.Style) {
	if !fill.HasBg {
		return
	}
	rect = rect.Intersect(b.Area)
	if rect.IsEmpty() {
		return
	}
	selection := l.selection().Bg
	for x := rect.X; x < rect.Right(); x++ {
		c := b.At(x, rect.Y)
		if c.Bg.Kind == tui.ColorReset || c.Bg == selection {
			c.Bg = fill.Bg
		}
	}
}

func (a *boardApp) focusButton(b *tui.Buffer, h tui.DialogHits, index int, role clistyle.Role) {
	if index >= 0 && index < len(h.Buttons) && h.Buttons[index] != nil {
		button := *h.Buttons[index]
		b.SetStyle(button, roleChip("", role, a.look).Style.WithModifier(tui.ModifierBold|tui.ModifierUnderlined))
		// Use the chip's padding so focus survives monochrome terminals
		// and remains separate from a hovered destructive action.
		if button.Width >= 3 && b.At(button.X, button.Y).Symbol == " " {
			b.At(button.X, button.Y).SetSymbol("›")
		}
	}
}
