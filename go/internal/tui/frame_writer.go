package tui

import (
	"strconv"
	"strings"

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
	var updates []CellUpdate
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
		currentWidth := clistyle.DisplayWidth(current.Symbol)
		skip = max(currentWidth-1, 0)
		invalidated = max(max(currentWidth, clistyle.DisplayWidth(before.Symbol)), invalidated) - 1
		invalidated = max(invalidated, 0)
	}
	return updates
}

func colorSGR(c Color, background bool) string {
	base := 30
	if background {
		base = 40
	}
	switch c.Kind {
	case ColorReset:
		return strconv.Itoa(base + 9)
	case ColorIndexed:
		return strconv.Itoa(base+8) + ";5;" + strconv.Itoa(int(c.Index))
	case ColorRGB:
		return strconv.Itoa(base+8) + ";2;" + strconv.Itoa(int(c.R)) + ";" + strconv.Itoa(int(c.G)) + ";" + strconv.Itoa(int(c.B))
	case ColorDarkGray, ColorLightRed, ColorLightGreen, ColorLightYellow, ColorLightBlue, ColorLightMagenta, ColorLightCyan, ColorWhite:
		return strconv.Itoa(base + 60 + int(c.Kind-ColorDarkGray))
	}
	// Black, Red … Gray are the eight normal colors.
	return strconv.Itoa(base + int(c.Kind-ColorBlack))
}

// modifierSGR is ratatui's ModifierDiff: what turns from into to.
func modifierSGR(from, to Modifier) []string {
	var codes []string
	removed, added := from&^to, to&^from
	off := []struct {
		m    Modifier
		code string
	}{{ModifierReversed, "27"}, {ModifierBold, "22"}, {ModifierItalic, "23"}, {ModifierUnderlined, "24"},
		{ModifierDim, "22"}, {ModifierCrossedOut, "29"}, {ModifierSlowBlink, "25"}, {ModifierRapidBlink, "25"}, {ModifierHidden, "28"}}
	for _, each := range off {
		if removed&each.m == 0 {
			continue
		}
		codes = append(codes, each.code)
		// 22 clears both bold and dim: put back the one that stays.
		if each.m == ModifierBold && to&ModifierDim != 0 {
			codes = append(codes, "2")
		}
		if each.m == ModifierDim && to&ModifierBold != 0 {
			codes = append(codes, "1")
		}
	}
	on := []struct {
		m    Modifier
		code string
	}{{ModifierReversed, "7"}, {ModifierBold, "1"}, {ModifierItalic, "3"}, {ModifierUnderlined, "4"},
		{ModifierDim, "2"}, {ModifierCrossedOut, "9"}, {ModifierSlowBlink, "5"}, {ModifierRapidBlink, "6"}, {ModifierHidden, "8"}}
	for _, each := range on {
		if added&each.m != 0 {
			codes = append(codes, each.code)
		}
	}
	return codes
}

// WriteUpdates encodes updates as terminal output, ending with the colors
// and attributes reset.
func WriteUpdates(out *strings.Builder, updates []CellUpdate) {
	fg, bg, modifier := ResetColor, ResetColor, ModifierEmpty
	last := struct {
		x, y uint16
		ok   bool
	}{}
	for _, update := range updates {
		if !last.ok || update.Y != last.y || update.X != last.x+1 {
			out.WriteString("\x1b[" + strconv.Itoa(int(update.Y)+1) + ";" + strconv.Itoa(int(update.X)+1) + "H")
		}
		last.x, last.y, last.ok = update.X, update.Y, true
		cell := update.Cell
		if cell.Modifier != modifier {
			if codes := modifierSGR(modifier, cell.Modifier); len(codes) > 0 {
				out.WriteString("\x1b[" + strings.Join(codes, ";") + "m")
			}
			modifier = cell.Modifier
		}
		if cell.Fg != fg {
			out.WriteString("\x1b[" + colorSGR(cell.Fg, false) + "m")
			fg = cell.Fg
		}
		if cell.Bg != bg {
			out.WriteString("\x1b[" + colorSGR(cell.Bg, true) + "m")
			bg = cell.Bg
		}
		out.WriteString(cell.Symbol)
	}
	out.WriteString("\x1b[39m\x1b[49m\x1b[0m")
}
