package clistyle

import (
	"strconv"
	"strings"
	"unicode"
)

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

// ForeignRun is text sharing one set of attributes.
type ForeignRun struct {
	Text string
	Attr ForeignAttr
}

const maxForeignParams = 32

// ParseForeign reads another program's terminal text as rows of runs. Only
// colours and text attributes survive; every other escape sequence and
// control is dropped, so the text can never move the cursor, retitle the
// terminal or write to the clipboard.
func ParseForeign(text string) [][]ForeignRun {
	var rows [][]ForeignRun
	var row []ForeignRun
	var attr ForeignAttr
	var word strings.Builder
	flush := func() {
		if word.Len() > 0 {
			row = append(row, ForeignRun{Text: word.String(), Attr: attr})
			word.Reset()
		}
	}
	runes := []rune(text)
	next := func(i *int) (rune, bool) {
		if *i >= len(runes) {
			return 0, false
		}
		r := runes[*i]
		*i++
		return r, true
	}
	for i := 0; i < len(runes); {
		character := runes[i]
		i++
		switch {
		case character == '\n':
			flush()
			rows = append(rows, row)
			row = nil
		case character == '\t':
			word.WriteByte(' ')
		case character == '\x1b' || character == '\u009b':
			kind, ok := '[', true
			if character == '\x1b' {
				kind, ok = next(&i)
			}
			if !ok {
				continue
			}
			switch {
			case kind == '[':
				var params strings.Builder
				final := rune(0)
				for {
					r, ok := next(&i)
					if !ok {
						break
					}
					if r >= 0x40 && r <= 0x7e {
						final = r
						break
					}
					if params.Len() < 256 {
						params.WriteRune(r)
					}
				}
				if final == 'm' {
					flush()
					applySGR(&attr, params.String())
				}
			case kind == ']' || kind == 'P' || kind == 'X' || kind == '^' || kind == '_':
				// String sequences end at BEL or ST and carry nothing drawn.
				for {
					r, ok := next(&i)
					if !ok || r == '\x07' {
						break
					}
					if r == '\x1b' {
						if i < len(runes) && runes[i] == '\\' {
							i++
						}
						break
					}
				}
			case kind >= 0x20 && kind <= 0x2f:
				// A two-byte escape with an intermediate byte.
				next(&i)
			}
		case unicode.IsControl(character):
		default:
			word.WriteRune(character)
		}
	}
	flush()
	if len(row) > 0 {
		rows = append(rows, row)
	}
	return rows
}

func applySGR(attr *ForeignAttr, params string) {
	for _, b := range []byte(params) {
		if !(b >= '0' && b <= '9' || b == ';' || b == ':') {
			return
		}
	}
	groups := strings.Split(params, ";")
	if len(groups) > maxForeignParams {
		groups = groups[:maxForeignParams]
	}
	empty := true
	for _, group := range groups {
		empty = empty && group == ""
	}
	if empty {
		*attr = ForeignAttr{}
		return
	}
	number := func(text string) (uint16, bool) {
		value, err := strconv.ParseUint(text, 10, 16)
		return uint16(value), err == nil
	}
	shade := func(s Shade) *Shade { return &s }
	for index := 0; index < len(groups); {
		sub := strings.Split(groups[index], ":")
		code, _ := number(sub[0])
		index++
		switch {
		case code == 0:
			*attr = ForeignAttr{}
		case code == 1:
			attr.Bold = true
		case code == 2:
			attr.Dim = true
		case code == 3:
			attr.Italic = true
		case code == 4:
			attr.Underline = true
		case code == 7:
			attr.Reverse = true
		case code == 22:
			attr.Bold, attr.Dim = false, false
		case code == 23:
			attr.Italic = false
		case code == 24:
			attr.Underline = false
		case code == 27:
			attr.Reverse = false
		case code >= 30 && code <= 37:
			attr.Fg = shade(IndexedShade(uint8(code - 30)))
		case code == 39:
			attr.Fg = nil
		case code >= 40 && code <= 47:
			attr.Bg = shade(IndexedShade(uint8(code - 40)))
		case code == 49:
			attr.Bg = nil
		case code >= 90 && code <= 97:
			attr.Fg = shade(IndexedShade(uint8(code - 90 + 8)))
		case code >= 100 && code <= 107:
			attr.Bg = shade(IndexedShade(uint8(code - 100 + 8)))
		case code == 38 || code == 48:
			// 38;5;n and 38;2;r;g;b, or the colon forms 38:5:n, 38:2:r:g:b and
			// 38:2:cs:r:g:b, read by position: the colour space may be empty.
			type part struct {
				value uint16
				ok    bool
			}
			var parts []part
			if len(sub) > 1 {
				for _, text := range sub[1:] {
					value, ok := number(text)
					parts = append(parts, part{value, ok})
				}
			} else {
				take := 0
				if index < len(groups) {
					if value, ok := number(groups[index]); ok && value == 5 {
						take = 2
					} else if ok && value == 2 {
						take = 4
					}
				}
				for _, text := range groups[index:min(index+take, len(groups))] {
					value, ok := number(text)
					parts = append(parts, part{value, ok})
				}
				index += take
			}
			byteAt := func(at int) (uint8, bool) {
				if at >= len(parts) || !parts[at].ok || parts[at].value > 255 {
					return 0, false
				}
				return uint8(parts[at].value), true
			}
			var paint *Shade
			if len(parts) > 0 && parts[0].ok {
				switch parts[0].value {
				case 5:
					if n, ok := byteAt(1); ok {
						paint = shade(IndexedShade(n))
					}
				case 2:
					from := 1
					if len(parts) >= 5 {
						from = 2
					}
					r, okR := byteAt(from)
					g, okG := byteAt(from + 1)
					b, okB := byteAt(from + 2)
					if okR && okG && okB {
						paint = shade(RGBShade(r, g, b))
					}
				}
			}
			if paint != nil {
				if code == 38 {
					attr.Fg = paint
				} else {
					attr.Bg = paint
				}
			}
		}
	}
}

// ForeignWidth is the cells a row takes.
func ForeignWidth(row []ForeignRun) int {
	total := 0
	for _, run := range row {
		total += DisplayWidth(run.Text)
	}
	return total
}
