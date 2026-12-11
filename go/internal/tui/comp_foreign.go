package tui

import (
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/vt100"
)

func foreignColor(shade clistyle.Shade, depth clistyle.Depth) (Color, bool) {
	switch {
	case depth == clistyle.NoColor:
		return Color{}, false
	case depth == clistyle.ANSI16:
		return IndexedColor(shade.Nearest16()), true
	case shade.RGB:
		return RGBColor(shade.R, shade.G, shade.B), true
	}
	return IndexedColor(shade.Index), true
}

// ForeignStyle is attr's style on a terminal of depth: colours as far as it
// allows, attributes always (foreign::style).
func ForeignStyle(attr clistyle.ForeignAttr, depth clistyle.Depth) Style {
	style := NewStyle()
	if attr.Fg != nil {
		if fg, ok := foreignColor(*attr.Fg, depth); ok {
			style = style.WithFg(fg)
		}
	}
	if attr.Bg != nil {
		if bg, ok := foreignColor(*attr.Bg, depth); ok {
			style = style.WithBg(bg)
		}
	}
	for _, each := range []struct {
		on       bool
		modifier Modifier
	}{{attr.Bold, ModifierBold}, {attr.Dim, ModifierDim}, {attr.Italic, ModifierItalic}, {attr.Underline, ModifierUnderlined}, {attr.Reverse, ModifierReversed}} {
		if each.on {
			style = style.WithModifier(each.modifier)
		}
	}
	return style
}

func cellShade(color vt100.Color) *clistyle.Shade {
	switch color.Kind {
	case vt100.ColorIndexed:
		shade := clistyle.IndexedShade(color.Index)
		return &shade
	case vt100.ColorRGB:
		shade := clistyle.RGBShade(color.Red, color.Green, color.Blue)
		return &shade
	}
	return nil
}

// CellAttr is a screen cell's colours and attributes as foreign data.
func CellAttr(attributes vt100.Attributes) clistyle.ForeignAttr {
	return clistyle.ForeignAttr{Fg: cellShade(attributes.Foreground), Bg: cellShade(attributes.Background),
		Bold: attributes.Bold, Dim: attributes.Dim, Italic: attributes.Italic, Underline: attributes.Underline, Reverse: attributes.Inverse}
}
