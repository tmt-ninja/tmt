package vt100

import (
	"strconv"
	"strings"
)

// StateFormatted encodes the current visible contents, cursor, drawing
// attributes and input modes, using vt100's native escape sequences.
// The PTY protocol adds its own alternate-screen prefix when needed.
func (s *Screen) StateFormatted() []byte {
	grid := s.grid()
	f := formatter{cols: grid.cols}
	f.mode(25, !s.modes.HideCursor)
	f.bytes = append(f.bytes, "\x1b[m\x1b[H\x1b[J"...)
	wrapping := false
	for i, row := range grid.rows {
		f.row(i, row, wrapping)
		wrapping = row.wrapped
	}
	f.cursor(grid)
	f.style(s.attrs)
	if s.modes.ApplicationKeypad {
		f.bytes = append(f.bytes, "\x1b="...)
	} else {
		f.bytes = append(f.bytes, "\x1b>"...)
	}
	f.mode(1, s.modes.ApplicationCursor)
	f.mode(2004, s.modes.BracketedPaste)
	mouse := [...]int{0, 9, 1000, 1002, 1003}
	if mode := mouse[s.modes.Mouse]; mode != 0 {
		f.mode(mode, true)
	}
	encoding := [...]int{0, 1005, 1006}
	if mode := encoding[s.modes.MouseEncoding]; mode != 0 {
		f.mode(mode, true)
	}
	return f.bytes
}

type formatter struct {
	bytes []byte
	pos   position
	attrs Attributes
	cols  int
}

func (f *formatter) mode(mode int, enabled bool) {
	f.bytes = append(f.bytes, "\x1b[?"...)
	f.number(mode)
	if enabled {
		f.bytes = append(f.bytes, 'h')
	} else {
		f.bytes = append(f.bytes, 'l')
	}
}

func (f *formatter) number(value int) {
	f.bytes = strconv.AppendInt(f.bytes, int64(value), 10)
}

func (f *formatter) move(to position) {
	switch {
	case f.pos == to:
	case f.pos.row+1 == to.row && to.col == 0:
		f.bytes = append(f.bytes, "\r\n"...)
	case f.pos.row == to.row && f.pos.col < to.col:
		f.count('C', to.col-f.pos.col)
	case to == (position{}):
		f.bytes = append(f.bytes, "\x1b[H"...)
	default:
		f.bytes = append(f.bytes, "\x1b["...)
		f.number(to.row + 1)
		f.bytes = append(f.bytes, ';')
		f.number(to.col + 1)
		f.bytes = append(f.bytes, 'H')
	}
	f.pos = to
}

func (f *formatter) count(final byte, count int) {
	if count <= 0 {
		return
	}
	f.bytes = append(f.bytes, "\x1b["...)
	if count != 1 {
		f.number(count)
	}
	f.bytes = append(f.bytes, final)
}

func (f *formatter) row(index int, r row, wrapping bool) {
	if wrapping && r.cells[0] == (Cell{}) {
		f.style(Attributes{})
		f.bytes = append(f.bytes, " \x08\x1b[X"...)
		f.pos = position{row: index}
	}

	eraseCol := -1
	var eraseAttrs Attributes
	skip := false
	for column, cell := range r.cells {
		if skip {
			skip = false
			continue
		}
		skip = cell.Wide
		if eraseCol >= 0 && (cell.Text != "" || cell.Attributes != eraseAttrs) {
			f.eraseAt(position{index, eraseCol}, wrapping, eraseAttrs)
			f.count('X', column-eraseCol)
			eraseCol = -1
		}
		if cell == (Cell{}) {
			continue
		}
		if cell.Text == "" {
			if eraseCol < 0 {
				eraseCol, eraseAttrs = column, cell.Attributes
			}
			continue
		}
		width := 1
		if cell.Wide {
			width = 2
		}
		if !wrapping || f.pos.row+1 != index || f.pos.col < f.cols-width+1 || column != 0 {
			f.move(position{index, column})
		}
		f.pos = position{index, column + width}
		f.style(cell.Attributes)
		f.bytes = append(f.bytes, cell.Text...)
	}
	if eraseCol >= 0 {
		f.eraseAt(position{index, eraseCol}, wrapping, eraseAttrs)
		f.bytes = append(f.bytes, "\x1b[K"...)
	}
}

func (f *formatter) eraseAt(pos position, wrapping bool, attrs Attributes) {
	if wrapping && f.pos.row+1 == pos.row && f.pos.col >= f.cols {
		if pos.col == 0 {
			f.bytes = append(f.bytes, " \x08"...)
		} else {
			f.bytes = append(f.bytes, strings.Repeat(" ", pos.col)...)
		}
		f.pos = pos
	} else {
		f.move(pos)
	}
	f.style(attrs)
}

func (f *formatter) cursor(grid *grid) {
	target := grid.pos
	if target.col < f.cols || target == f.pos {
		f.move(target)
		return
	}
	// A cursor can sit just past the last column. Native reprints the last
	// visible cell, then advances across blank rows with LF, to preserve it.
	attrs := f.attrs
	for row := target.row; row >= 0; row-- {
		cells := grid.rows[row].cells
		column := f.cols - 1
		if cells[column].Continuation && column > 0 {
			column--
		}
		cell := cells[column]
		if cell.Text == "" {
			continue
		}
		if row == target.row || f.pos.row != row || f.pos.col < f.cols {
			f.move(position{row, column})
			f.style(cell.Attributes)
			f.bytes = append(f.bytes, cell.Text...)
			f.style(attrs)
		}
		f.bytes = append(f.bytes, strings.Repeat("\n", target.row-row)...)
		f.pos = target
		return
	}
	pos := position{target.row, f.cols - 1}
	f.move(pos)
	f.bytes = append(f.bytes, ' ')
	f.style(grid.rows[pos.row].cells[pos.col].Attributes)
	f.bytes = append(f.bytes, "\x1b7\x08\x1b[X\x1b8"...)
	f.style(attrs)
	f.pos = target
}

func (f *formatter) style(next Attributes) {
	old := f.attrs
	if old == next {
		return
	}
	f.attrs = next
	if next == (Attributes{}) {
		f.bytes = append(f.bytes, "\x1b[m"...)
		return
	}
	var params [14]int
	values := params[:0]
	if old.Foreground != next.Foreground {
		values = colorParameters(values, next.Foreground, 30)
	}
	if old.Background != next.Background {
		values = colorParameters(values, next.Background, 40)
	}
	if old.Bold != next.Bold || old.Dim != next.Dim {
		switch {
		case next.Bold:
			values = append(values, 1)
		case next.Dim:
			values = append(values, 2)
		default:
			values = append(values, 22)
		}
	}
	for _, attr := range [...]struct {
		before, after bool
		code          int
	}{
		{old.Italic, next.Italic, 3}, {old.Underline, next.Underline, 4}, {old.Inverse, next.Inverse, 7},
	} {
		if attr.before != attr.after {
			code := attr.code
			if !attr.after {
				code += 20
			}
			values = append(values, code)
		}
	}
	f.bytes = append(f.bytes, "\x1b["...)
	for i, value := range values {
		if i != 0 {
			f.bytes = append(f.bytes, ';')
		}
		f.number(value)
	}
	f.bytes = append(f.bytes, 'm')
}

func colorParameters(values []int, color Color, base int) []int {
	switch color.Kind {
	case ColorIndexed:
		switch {
		case color.Index < 8:
			return append(values, base+int(color.Index))
		case color.Index < 16:
			return append(values, base+52+int(color.Index))
		default:
			return append(values, base+8, 5, int(color.Index))
		}
	case ColorRGB:
		return append(values, base+8, 2, int(color.Red), int(color.Green), int(color.Blue))
	default:
		return append(values, base+9)
	}
}
