package vt100

import "slices"

// history holds the lines that scrolled off the top of the normal screen.
// Lines are numbered from the first that ever left, so a line keeps its
// number while newer ones arrive and the oldest are dropped.
type history struct {
	limit int
	lines [][]Cell
	end   int // the number after the newest line
}

func (h *history) add(cells []Cell) {
	h.end++
	if h.limit == 0 {
		return
	}
	for len(cells) > 0 && cells[len(cells)-1] == (Cell{}) {
		cells = cells[:len(cells)-1]
	}
	if len(h.lines) >= h.limit {
		drop := len(h.lines) - h.limit + 1
		clear(h.lines[:drop])
		h.lines = h.lines[drop:]
	}
	h.lines = append(h.lines, slices.Clone(cells))
}

// KeepHistory keeps up to limit lines that scroll off from now on.
func (s *Screen) KeepHistory(limit int) { s.history.limit = max(limit, 0) }

// History is how many lines are kept above the screen, and the number of
// the screen's first line. The alternate screen has no history.
func (s *Screen) History() (kept, top int) {
	if s.modes.AlternateScreen {
		return 0, s.history.end
	}
	return len(s.history.lines), s.history.end
}

// Line is the cells of a numbered line, kept or on the screen. A kept line
// may be shorter or longer than the screen is wide now. The cells are the
// caller's: later output does not change them.
func (s *Screen) Line(number int) ([]Cell, bool) {
	kept, top := s.History()
	g := s.grid()
	switch {
	case number >= top && number-top < len(g.rows):
		return slices.Clone(g.rows[number-top].cells), true
	case number < top && number >= top-kept:
		return s.history.lines[number-(top-kept)], true
	}
	return nil, false
}
