package tui

import (
	"strings"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/vt100"
)

// TerminalScreen applies another program's output and snapshots without
// performing terminal I/O. It keeps the program's colors and attributes.
type TerminalScreen struct {
	parser *vt100.Parser
	// back is how many lines above the live screen the view is.
	back int
}

func NewTerminalScreen(cols, rows uint16) *TerminalScreen {
	return &TerminalScreen{parser: vt100.New(rows, cols)}
}

func TerminalScreenFromSnapshot(cols, rows uint16, data []byte) *TerminalScreen {
	screen := NewTerminalScreen(cols, rows)
	screen.Feed(data)
	return screen
}

// KeepHistory keeps up to lines that scroll off the top from now on.
func (s *TerminalScreen) KeepHistory(lines int) { s.parser.Screen().KeepHistory(lines) }

// Feed applies output. A view that is scrolled back stays on its lines.
func (s *TerminalScreen) Feed(data []byte) {
	_, before := s.parser.Screen().History()
	s.parser.Feed(data)
	kept, after := s.parser.Screen().History()
	if s.back > 0 {
		s.back = min(s.back+after-before, kept)
	}
}

// Scroll moves the view by lines, back when positive, and stops at the
// oldest kept line and at the live screen.
func (s *TerminalScreen) Scroll(lines int) {
	kept, _ := s.parser.Screen().History()
	s.back = min(max(s.back+min(max(lines, -s.back), kept), 0), kept)
}

// Line is the cells of a line by its number, as TerminalFrame.Top counts.
func (s *TerminalScreen) Line(number int) ([]vt100.Cell, bool) {
	return s.parser.Screen().Line(number)
}

func (s *TerminalScreen) Resize(cols, rows uint16) {
	s.parser.Screen().Resize(rows, cols)
}

func (s *TerminalScreen) Size() (cols, rows uint16) {
	rows, cols = s.parser.Screen().Size()
	return cols, rows
}

func (s *TerminalScreen) Modes() vt100.Modes { return s.parser.Screen().Modes() }

type TerminalPoint struct {
	Column, Row uint16
}

// TerminalFrame is a copy of the visible cells, top row first. The caret
// remains available to input methods while the program hides the cursor.
type TerminalFrame struct {
	Cols, Rows    uint16
	Cells         []vt100.Cell
	Cursor, Caret *TerminalPoint
	Modes         vt100.Modes
	// Scrolled is how many lines the view is back from the live screen; it
	// then has no cursor or caret. Top is the number of its first line,
	// which stays with the line while others scroll off.
	Scrolled, Top int
}

func (s *TerminalScreen) Frame() TerminalFrame {
	screen := s.parser.Screen()
	rows, cols := screen.Size()
	_, top := screen.History()
	frame := TerminalFrame{
		Scrolled: s.back,
		Top:      top - s.back,
		Cols:     cols,
		Rows:     rows,
		Cells:    make([]vt100.Cell, 0, int(cols)*int(rows)),
		Modes:    screen.Modes(),
	}
	for row := range rows {
		line, _ := screen.Line(frame.Top + int(row))
		line = line[:min(len(line), int(cols))]
		frame.Cells = append(frame.Cells, line...)
		frame.Cells = append(frame.Cells, make([]vt100.Cell, int(cols)-len(line))...)
	}
	if s.back > 0 {
		return frame
	}
	row, col := screen.Cursor()
	if row < rows && col < cols {
		caret := TerminalPoint{Column: col, Row: row}
		frame.Caret = &caret
		if !frame.Modes.HideCursor {
			cursor := caret
			frame.Cursor = &cursor
		}
	}
	return frame
}

func (f TerminalFrame) Cell(column, row uint16) (vt100.Cell, bool) {
	if column >= f.Cols || row >= f.Rows {
		return vt100.Cell{}, false
	}
	index := int(row)*int(f.Cols) + int(column)
	if index >= len(f.Cells) {
		return vt100.Cell{}, false
	}
	return f.Cells[index], true
}

// LineText is cells as text, one symbol per cell; a wide character's second
// cell adds nothing.
func LineText(cells []vt100.Cell) string {
	var text strings.Builder
	for _, cell := range cells {
		switch {
		case cell.Continuation:
		case cell.Text == "":
			text.WriteByte(' ')
		default:
			text.WriteString(cell.Text)
		}
	}
	return strings.TrimRightFunc(text.String(), unicode.IsSpace)
}

func (f TerminalFrame) RowText(row uint16) string {
	if row >= f.Rows {
		return ""
	}
	start := int(row) * int(f.Cols)
	return LineText(f.Cells[min(start, len(f.Cells)):min(start+int(f.Cols), len(f.Cells))])
}
