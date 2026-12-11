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
}

func NewTerminalScreen(cols, rows uint16) *TerminalScreen {
	return &TerminalScreen{parser: vt100.New(rows, cols)}
}

func TerminalScreenFromSnapshot(cols, rows uint16, data []byte) *TerminalScreen {
	screen := NewTerminalScreen(cols, rows)
	screen.Feed(data)
	return screen
}

func (s *TerminalScreen) Feed(data []byte) { s.parser.Feed(data) }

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
}

func (s *TerminalScreen) Frame() TerminalFrame {
	screen := s.parser.Screen()
	rows, cols := screen.Size()
	frame := TerminalFrame{
		Cols:  cols,
		Rows:  rows,
		Cells: make([]vt100.Cell, 0, int(cols)*int(rows)),
		Modes: screen.Modes(),
	}
	for row := range rows {
		for col := range cols {
			cell, _ := screen.Cell(row, col)
			frame.Cells = append(frame.Cells, cell)
		}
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

func (f TerminalFrame) RowText(row uint16) string {
	var text strings.Builder
	for col := range f.Cols {
		cell, ok := f.Cell(col, row)
		if !ok {
			break
		}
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
