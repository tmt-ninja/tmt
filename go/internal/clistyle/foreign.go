package clistyle

// Another program's terminal colours and text attributes, read as data
// (tmt_cli_style::foreign). The colours are the program's own, not TMT's
// design tokens; a renderer maps them to the terminal's Depth.

// Shade is a colour as the screen named it: 0–15 are the terminal's own
// colours, 16–255 the xterm cube and grays, or an RGB triple.
type Shade struct {
	RGB     bool
	Index   uint8
	R, G, B uint8
}

func IndexedShade(n uint8) Shade   { return Shade{Index: n} }
func RGBShade(r, g, b uint8) Shade { return Shade{RGB: true, R: r, G: g, B: b} }

// ForeignAttr is one cell's colours and attributes.
type ForeignAttr struct {
	Fg, Bg                                *Shade
	Bold, Dim, Italic, Underline, Reverse bool
}

// base16 is the xterm palette's 16 colours, for the nearest-colour map at ANSI16.
var base16 = [16][3]uint8{
	{0, 0, 0}, {205, 0, 0}, {0, 205, 0}, {205, 205, 0}, {0, 0, 238}, {205, 0, 205}, {0, 205, 205}, {229, 229, 229},
	{127, 127, 127}, {255, 0, 0}, {0, 255, 0}, {255, 255, 0}, {92, 92, 255}, {255, 0, 255}, {0, 255, 255}, {255, 255, 255},
}

func (s Shade) rgb() [3]uint8 {
	switch {
	case s.RGB:
		return [3]uint8{s.R, s.G, s.B}
	case s.Index < 16:
		return base16[s.Index]
	case s.Index < 232:
		n := s.Index - 16
		level := func(step uint8) uint8 {
			if step == 0 {
				return 0
			}
			return 55 + 40*step
		}
		return [3]uint8{level(n / 36), level(n / 6 % 6), level(n % 6)}
	}
	gray := 8 + 10*(s.Index-232)
	return [3]uint8{gray, gray, gray}
}

// Nearest16 is the terminal colour nearest the shade.
func (s Shade) Nearest16() uint8 {
	if !s.RGB && s.Index < 16 {
		return s.Index
	}
	color := s.rgb()
	distance := func(other [3]uint8) uint32 {
		total := uint32(0)
		for i := range 3 {
			d := int32(color[i]) - int32(other[i])
			total += uint32(d * d)
		}
		return total
	}
	best := uint8(0)
	for n := uint8(1); n < 16; n++ {
		if distance(base16[n]) < distance(base16[best]) {
			best = n
		}
	}
	return best
}
