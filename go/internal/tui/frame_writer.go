package tui

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// Writing frames to a terminal (ratatui Buffer::diff and its crossterm
// backend's draw): only changed cells, with cursor moves and SGR changes
// between them.

// CellUpdate is one changed cell at x, y.
type CellUpdate struct {
	X, Y uint16
	Cell BufferCell
}

// Diff lists the cells of next that differ from previous (same area). A
// wide symbol hides the cells it covers; a cell a wide symbol covered
// before is drawn again.
func Diff(previous, next *Buffer) []CellUpdate {
	return AppendDiff(nil, previous, next)
}

// AppendDiff appends the same updates as Diff to caller-owned storage.
func AppendDiff(updates []CellUpdate, previous, next *Buffer) []CellUpdate {
	invalidated, skip := 0, 0
	width := int(next.Area.Width)
	for i, current := range next.Content {
		before := BufferCell{Symbol: " ", Fg: ResetColor, Bg: ResetColor}
		if previous != nil && i < len(previous.Content) {
			before = previous.Content[i]
		}
		if !current.Skip && (previous == nil || current != before || invalidated > 0) && skip == 0 {
			updates = append(updates, CellUpdate{X: next.Area.X + uint16(i%width), Y: next.Area.Y + uint16(i/width), Cell: current})
		}
		currentWidth := symbolWidth(current.Symbol)
		skip = max(currentWidth-1, 0)
		priorWidth := currentWidth
		if current.Symbol != before.Symbol {
			priorWidth = symbolWidth(before.Symbol)
		}
		invalidated = max(currentWidth, priorWidth, invalidated) - 1
		invalidated = max(invalidated, 0)
	}
	return updates
}

// symbolWidth is a cell symbol's display width; a printable ASCII byte, the
// common cell, skips the grapheme width tables.
func symbolWidth(symbol string) int {
	if len(symbol) == 1 && symbol[0] >= 0x20 && symbol[0] < 0x7f {
		return 1
	}
	// Box drawing, block elements and Braille dominate Flow. Only a
	// single rune qualifies, never a sequence with combining marks.
	if len(symbol) == 3 {
		r, _ := utf8.DecodeRuneInString(symbol)
		if (r >= 0x2500 && r <= 0x259f) || (r >= 0x2800 && r <= 0x28ff) {
			return 1
		}
	}
	return clistyle.DisplayWidth(symbol)
}

// modifierOff and modifierOn are ratatui's ModifierDiff codes, in its order.
var modifierOff = []struct {
	m    Modifier
	code string
}{{ModifierReversed, "27"}, {ModifierBold, "22"}, {ModifierItalic, "23"}, {ModifierUnderlined, "24"},
	{ModifierDim, "22"}, {ModifierCrossedOut, "29"}, {ModifierSlowBlink, "25"}, {ModifierRapidBlink, "25"}, {ModifierHidden, "28"}}

var modifierOn = []struct {
	m    Modifier
	code string
}{{ModifierReversed, "7"}, {ModifierBold, "1"}, {ModifierItalic, "3"}, {ModifierUnderlined, "4"},
	{ModifierDim, "2"}, {ModifierCrossedOut, "9"}, {ModifierSlowBlink, "5"}, {ModifierRapidBlink, "6"}, {ModifierHidden, "8"}}

// WriteUpdates encodes updates as terminal output, ending with the colors
// and attributes reset. Sequences are appended to one scratch buffer, so a
// repaint allocates per frame, not per cell.
func WriteUpdates(out *strings.Builder, updates []CellUpdate) {
	fg, bg, modifier := ResetColor, ResetColor, ModifierEmpty
	last := struct {
		x, y uint16
		ok   bool
	}{}
	scratch := make([]byte, 0, 64)
	out.Grow(len(updates) * 2)
	for _, update := range updates {
		scratch = scratch[:0]
		if !last.ok || update.Y != last.y || update.X != last.x+1 {
			scratch = append(scratch, "\x1b["...)
			scratch = strconv.AppendInt(scratch, int64(update.Y)+1, 10)
			scratch = append(scratch, ';')
			scratch = strconv.AppendInt(scratch, int64(update.X)+1, 10)
			scratch = append(scratch, 'H')
		}
		last.x, last.y, last.ok = update.X, update.Y, true
		cell := update.Cell
		if cell.Modifier != modifier {
			scratch = appendModifierSGR(scratch, modifier, cell.Modifier)
			modifier = cell.Modifier
		}
		if cell.Fg != fg {
			scratch = appendColorSGR(scratch, cell.Fg, false)
			fg = cell.Fg
		}
		if cell.Bg != bg {
			scratch = appendColorSGR(scratch, cell.Bg, true)
			bg = cell.Bg
		}
		if strings.Contains(cell.Symbol, "\ufe0f") {
			// Terminals disagree on whether this selector makes a symbol two
			// cells wide. Fill both cells first, so none keeps old text.
			for range symbolWidth(cell.Symbol) {
				scratch = append(scratch, ' ')
			}
			scratch = append(scratch, "\x1b["...)
			scratch = strconv.AppendInt(scratch, int64(update.Y)+1, 10)
			scratch = append(scratch, ';')
			scratch = strconv.AppendInt(scratch, int64(update.X)+1, 10)
			scratch = append(scratch, 'H')
		}
		out.Write(scratch)
		out.WriteString(cell.Symbol)
	}
	out.WriteString("\x1b[39m\x1b[49m\x1b[0m")
}

// appendColorSGR appends colorSGR's sequence without building strings.
func appendColorSGR(dst []byte, c Color, background bool) []byte {
	base := int64(30)
	if background {
		base = 40
	}
	dst = append(dst, "\x1b["...)
	switch c.Kind {
	case ColorReset:
		dst = strconv.AppendInt(dst, base+9, 10)
	case ColorIndexed:
		dst = strconv.AppendInt(dst, base+8, 10)
		dst = append(dst, ";5;"...)
		dst = strconv.AppendInt(dst, int64(c.Index), 10)
	case ColorRGB:
		dst = strconv.AppendInt(dst, base+8, 10)
		dst = append(dst, ";2;"...)
		dst = strconv.AppendInt(dst, int64(c.R), 10)
		dst = append(dst, ';')
		dst = strconv.AppendInt(dst, int64(c.G), 10)
		dst = append(dst, ';')
		dst = strconv.AppendInt(dst, int64(c.B), 10)
	case ColorDarkGray, ColorLightRed, ColorLightGreen, ColorLightYellow, ColorLightBlue, ColorLightMagenta, ColorLightCyan, ColorWhite:
		dst = strconv.AppendInt(dst, base+60+int64(c.Kind-ColorDarkGray), 10)
	default:
		// Black, Red … Gray are the eight normal colors.
		dst = strconv.AppendInt(dst, base+int64(c.Kind-ColorBlack), 10)
	}
	return append(dst, 'm')
}

// appendModifierSGR appends ratatui's ModifierDiff from from to to as one
// sequence, nothing when nothing changes.
func appendModifierSGR(dst []byte, from, to Modifier) []byte {
	start, count := len(dst), 0
	dst = append(dst, "\x1b["...)
	code := func(c string) {
		if count > 0 {
			dst = append(dst, ';')
		}
		dst = append(dst, c...)
		count++
	}
	removed, added := from&^to, to&^from
	for _, each := range modifierOff {
		if removed&each.m == 0 {
			continue
		}
		code(each.code)
		// 22 clears both bold and dim: put back the one that stays.
		if each.m == ModifierBold && to&ModifierDim != 0 {
			code("2")
		}
		if each.m == ModifierDim && to&ModifierBold != 0 {
			code("1")
		}
	}
	for _, each := range modifierOn {
		if added&each.m != 0 {
			code(each.code)
		}
	}
	if count == 0 {
		return dst[:start]
	}
	return append(dst, 'm')
}
