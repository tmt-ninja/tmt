// Package vt100 ports the screen model used by tmt's pinned Rust vt100 crate.
// It retains the visible grids, and the lines that scroll off the top of the
// normal one only when its owner asks for them.
package vt100

import (
	"sort"
	"strings"
)

// Parser applies terminal output to a screen. Feed may split UTF-8 and
// terminal sequences at any byte.
type Parser struct {
	decoder decoder
	screen  Screen
}

// New returns an empty terminal with at least one row and column.
func New(rows, cols uint16) *Parser {
	return &Parser{screen: newScreen(int(max(rows, 1)), int(max(cols, 1)))}
}

func (p *Parser) Feed(output []byte) { p.decoder.process(&p.screen, output) }
func (p *Parser) Screen() *Screen    { return &p.screen }

type ColorKind uint8

const (
	ColorDefault ColorKind = iota
	ColorIndexed
	ColorRGB
)

// Color is a default color, a palette index, or an RGB triple.
type Color struct {
	Kind                    ColorKind
	Index, Red, Green, Blue uint8
}

type Attributes struct {
	Foreground, Background                Color
	Bold, Dim, Italic, Underline, Inverse bool
}

type Cell struct {
	Text               string
	Attributes         Attributes
	Wide, Continuation bool
}

type MouseMode uint8

const (
	MouseOff MouseMode = iota
	MousePress
	MousePressRelease
	MouseButtonMotion
	MouseAnyMotion
)

type MouseEncoding uint8

const (
	MouseDefault MouseEncoding = iota
	MouseUTF8
	MouseSGR
)

type Modes struct {
	ApplicationCursor, ApplicationKeypad, BracketedPaste, AlternateScreen bool
	HideCursor                                                            bool
	Mouse                                                                 MouseMode
	MouseEncoding                                                         MouseEncoding
}

type Screen struct {
	normal, alternate grid
	attrs, savedAttrs Attributes
	modes             Modes
	history           history
}

type position struct{ row, col int }

type row struct {
	cells   []Cell
	wrapped bool
}

type grid struct {
	rows                []row
	cols                int
	pos, saved          position
	top, bottom         int
	origin, savedOrigin bool
	// history takes the lines that leave the top; nil drops them.
	history *history
}

func newGrid(rows, cols int) grid {
	g := grid{rows: make([]row, rows), cols: cols, bottom: rows - 1}
	for i := range g.rows {
		g.rows[i].cells = make([]Cell, cols)
	}
	return g
}

func newScreen(rows, cols int) Screen {
	return Screen{normal: newGrid(rows, cols), alternate: newGrid(rows, cols)}
}

func (s *Screen) grid() *grid {
	if s.modes.AlternateScreen {
		return &s.alternate
	}
	s.normal.history = &s.history
	return &s.normal
}

func (s *Screen) Modes() Modes { return s.modes }

func (s *Screen) Size() (rows, cols uint16) {
	return uint16(len(s.normal.rows)), uint16(s.normal.cols)
}

func (s *Screen) Cursor() (row, col uint16) {
	pos := s.grid().pos
	return uint16(pos.row), uint16(pos.col)
}

func (s *Screen) Cell(row, col uint16) (Cell, bool) {
	g := s.grid()
	if int(row) >= len(g.rows) || int(col) >= g.cols {
		return Cell{}, false
	}
	return g.rows[row].cells[col], true
}

func (s *Screen) Resize(rows, cols uint16) {
	r, c := int(max(rows, 1)), int(max(cols, 1))
	s.normal.history = &s.history
	s.normal.resize(r, c)
	s.alternate.resize(r, c)
}

// resize drops the rows below the cursor first. When the rest is still too
// tall, the oldest rows leave the top as they do when output scrolls: a program
// that does not draw again has no other copy of its newest lines.
func (g *grid) resize(rows, cols int) {
	if g.bottom == len(g.rows)-1 {
		g.bottom = rows - 1
	}
	g.bottom = min(g.bottom, rows-1)
	if g.top > g.bottom {
		g.top = 0
	}
	if above := g.pos.row - (rows - 1); above > 0 {
		for _, gone := range g.rows[:above] {
			if g.history != nil {
				g.history.add(gone.cells)
			}
		}
		clear(g.rows[:above])
		g.rows = g.rows[above:]
		g.pos.row -= above
		g.saved.row = max(g.saved.row-above, 0)
	}
	for i := range g.rows {
		g.rows[i].wrapped = false
	}
	if cols != g.cols {
		for i := range g.rows {
			current := &g.rows[i]
			cells := make([]Cell, cols)
			copy(cells, current.cells)
			current.cells = cells
		}
	}
	g.cols = cols
	if rows < len(g.rows) {
		clear(g.rows[rows:])
		g.rows = g.rows[:rows]
	}
	for len(g.rows) < rows {
		g.rows = append(g.rows, row{cells: make([]Cell, cols)})
	}
	g.pos = position{min(g.pos.row, rows-1), min(g.pos.col, cols-1)}
	g.saved = position{min(g.saved.row, rows-1), min(g.saved.col, cols-1)}
}

func (s *Screen) Contents() string {
	var out strings.Builder
	wrapping := false
	for _, row := range s.grid().rows {
		next := 0
		for col, cell := range row.cells {
			if cell.Text == "" || col < next {
				continue
			}
			for ; next < col; next++ {
				out.WriteByte(' ')
			}
			out.WriteString(cell.Text)
			next++
			if cell.Wide {
				next++
			}
		}
		if next == 0 && wrapping {
			out.WriteByte('\n')
		}
		if !row.wrapped {
			out.WriteByte('\n')
		}
		wrapping = row.wrapped
	}
	return strings.TrimRight(out.String(), "\n")
}

type widthRange struct {
	first, last rune
	width       int
}

func runeWidth(r rune) int {
	if 0x20 <= r && r <= 0x7e {
		return 1
	}
	i := sort.Search(len(nonUnitWidths), func(i int) bool { return nonUnitWidths[i].last >= r })
	if i < len(nonUnitWidths) && r >= nonUnitWidths[i].first {
		return nonUnitWidths[i].width
	}
	return 1
}

func (s *Screen) print(r rune) {
	g := s.grid()
	width := runeWidth(r)
	if width < 0 || width > g.cols {
		return
	}
	if g.pos.col > g.cols-width {
		before := g.pos.row
		last := g.rows[before].cells[g.cols-1]
		g.pos.col = 0
		scrolled := g.lineFeed()
		if scrolled {
			before--
		}
		if before >= 0 {
			g.rows[before].wrapped = before+1 == g.pos.row && (last.Text != "" || last.Continuation)
		}
	}
	p := g.pos
	if width == 0 {
		if p.col == 0 {
			if p.row == 0 || !g.rows[p.row-1].wrapped {
				return
			}
			p = position{p.row - 1, g.cols}
		}
		col := p.col - 1
		cells := g.rows[p.row].cells
		if col > 0 && cells[col].Continuation {
			col--
		}
		cell := &cells[col]
		if len(cell.Text) < 18 {
			if cell.Text == "" {
				cell.Text = " "
			}
			cell.Text += string(r)
		}
		return
	}
	line := &g.rows[p.row]
	cells := line.cells
	if p.col > 0 && cells[p.col].Continuation {
		cells[p.col-1] = Cell{Attributes: s.attrs}
	}
	if cells[p.col].Wide && p.col+1 < g.cols {
		cells[p.col+1] = Cell{Text: " ", Attributes: s.attrs}
	}
	cells[p.col] = Cell{Text: string(r), Attributes: s.attrs, Wide: width == 2}
	if width == 2 {
		if cells[p.col+1].Wide && p.col+2 < g.cols {
			cells[p.col+2] = Cell{Attributes: s.attrs}
			if p.col+2 == g.cols-1 {
				line.wrapped = false
			}
		}
		cells[p.col+1] = Cell{Continuation: true}
	}
	g.pos.col += width
}

func (g *grid) lineFeed() (scrolled bool) {
	if g.pos.row == g.bottom {
		g.scroll(1, false)
		return true
	}
	g.pos.row = min(len(g.rows)-1, g.pos.row+1)
	return false
}

func (s *Screen) execute(b byte) {
	g := s.grid()
	switch b {
	case 8:
		g.pos.col = max(0, g.pos.col-1)
	case 9:
		g.pos.col = min((g.pos.col/8+1)*8, g.cols-1)
	case 10, 11, 12:
		g.lineFeed()
	case 13:
		g.pos.col = 0
	}
}

func (s *Screen) escape(intermediate []byte, b byte) {
	if len(intermediate) != 0 {
		return
	}
	switch b {
	case '7':
		g := s.grid()
		g.saved, g.savedOrigin, s.savedAttrs = g.pos, g.origin, s.attrs
	case '8':
		g := s.grid()
		g.pos, g.origin, s.attrs = g.saved, g.savedOrigin, s.savedAttrs
	case '=':
		s.modes.ApplicationKeypad = true
	case '>':
		s.modes.ApplicationKeypad = false
	case 'c':
		rows, cols := s.Size()
		kept := s.history
		*s = newScreen(int(rows), int(cols))
		s.history = history{limit: kept.limit, end: kept.end}
	case 'M':
		s.grid().reverseIndex()
	}
}

// Rows is native vt100 Screen::rows(0, cols): each row of the active screen
// as text, a gap before later contents as spaces, no trailing blank cells.
func (s *Screen) Rows() []string {
	g := s.grid()
	rows := make([]string, 0, len(g.rows))
	for _, row := range g.rows {
		var out strings.Builder
		next := 0
		for col, cell := range row.cells {
			if cell.Text == "" || col < next {
				continue
			}
			for ; next < col; next++ {
				out.WriteByte(' ')
			}
			out.WriteString(cell.Text)
			next++
			if cell.Wide {
				next++
			}
		}
		rows = append(rows, out.String())
	}
	return rows
}
