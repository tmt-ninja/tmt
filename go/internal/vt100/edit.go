package vt100

func (g *grid) inRegion() bool {
	return g.top <= g.pos.row && g.pos.row <= g.bottom
}

func (g *grid) setScrollRegion(top, bottom int) {
	bottom = min(bottom, len(g.rows)-1)
	if top >= bottom {
		top, bottom = 0, len(g.rows)-1
	}
	g.top, g.bottom = top, bottom
	g.pos = position{row: top}
}

func (g *grid) moveRow(delta int) {
	top, bottom := 0, len(g.rows)-1
	if g.inRegion() {
		top, bottom = g.top, g.bottom
	}
	g.pos.row = max(top, min(bottom, g.pos.row+delta))
}

func (g *grid) setPosition(row, col int) {
	if g.origin {
		row = max(g.top, min(g.bottom, row+g.top))
	}
	g.pos = position{min(len(g.rows)-1, row), min(g.cols-1, col)}
}

func (g *grid) slideBlank(from, to int) {
	if from < to {
		copy(g.rows[from:to], g.rows[from+1:to+1])
	} else if to < from {
		copy(g.rows[to+1:from+1], g.rows[to:from])
	}
	g.rows[to] = row{cells: make([]Cell, g.cols)}
}

func (g *grid) scroll(count int, down bool) {
	count = min(count, g.bottom-g.top+1)
	from, to := g.top, g.bottom
	if down {
		from, to = to, from
	}
	for range count {
		if !down && from == 0 && g.history != nil {
			g.history.add(g.rows[0].cells)
		}
		g.slideBlank(from, to)
		if down {
			g.rows[g.bottom].wrapped = false
		}
	}
}

func (g *grid) reverseIndex() {
	row := g.pos.row
	g.moveRow(-1)
	if row == g.top || row == 0 {
		g.scroll(1, true)
	}
}

func (g *grid) insertLines(count int) {
	pos := g.pos.row
	count = min(count, max(g.bottom-pos, pos-g.bottom)+1)
	for range count {
		g.slideBlank(g.bottom, pos)
		g.rows[g.bottom].wrapped = false
	}
}

func (g *grid) deleteLines(count int) {
	pos := g.pos.row
	count = min(count, len(g.rows)-pos)
	for range count {
		if pos <= g.bottom {
			g.slideBlank(pos, g.bottom)
		} else if pos > g.bottom+1 {
			g.slideBlank(pos-1, g.bottom+1)
		}
	}
}

func (g *grid) insertCells(count int) {
	r := &g.rows[g.pos.row]
	at := g.pos.col
	count = min(g.cols-at, count)
	if count > 0 {
		continuation := r.cells[at].Continuation
		r.cells[at].Continuation = false
		copy(r.cells[at+count:], r.cells[at:g.cols-count])
		clear(r.cells[at : at+count])
		r.cells[at].Continuation = continuation
	}
	if last := &r.cells[g.cols-1]; last.Wide {
		*last = Cell{Attributes: last.Attributes}
	}
	r.wrapped = false
}

func (g *grid) deleteCells(count int) {
	r := &g.rows[g.pos.row]
	at := g.pos.col
	end := g.cols
	for range min(count, g.cols-at) {
		r.clearWide(at)
		copy(r.cells[at:end-1], r.cells[at+1:end])
		end--
	}
	clear(r.cells[end:])
	r.wrapped = false
}

func (r *row) clearWide(col int) {
	cell := r.cells[col]
	other := col
	switch {
	case cell.Wide && col+1 < len(r.cells):
		other++
	case cell.Continuation && col > 0:
		other--
	default:
		return
	}
	r.cells[other] = Cell{Attributes: r.cells[other].Attributes}
}

func (r *row) erase(start, end int, attrs Attributes) {
	for col := start; col < end; col++ {
		wide := r.cells[col].Wide
		r.clearWide(col)
		r.cells[col] = Cell{Attributes: attrs}
		if col == len(r.cells)-1 || wide && col == len(r.cells)-2 {
			r.wrapped = false
		}
	}
}

func (r *row) clear(attrs Attributes) {
	for i := range r.cells {
		r.cells[i] = Cell{Attributes: attrs}
	}
	r.wrapped = false
}

func (s *Screen) erase(final byte, mode uint16) {
	g := s.grid()
	current := &g.rows[g.pos.row]
	switch mode {
	case 0:
		if final == 'J' {
			for i := g.pos.row + 1; i < len(g.rows); i++ {
				g.rows[i].clear(s.attrs)
			}
		}
		current.erase(g.pos.col, g.cols, s.attrs)
	case 1:
		if final == 'J' {
			for i := 0; i < g.pos.row; i++ {
				g.rows[i].clear(s.attrs)
			}
		}
		current.erase(0, min(g.cols, g.pos.col+1), s.attrs)
	case 2:
		if final == 'J' {
			for i := range g.rows {
				g.rows[i].clear(s.attrs)
			}
		} else {
			current.clear(s.attrs)
		}
	case 3:
		if final == 'J' {
			s.history.lines = nil
		}
	}
}
