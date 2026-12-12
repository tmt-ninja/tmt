package ops

import (
	"fmt"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
	"github.com/tmt-ninja/tmt/go/internal/tuicomponents"
)

// The one scroll model for panes that overflow (board/scroll.rs Scrolls):
// a position per pane (scrollOffsets) and where each pane was drawn this
// frame.

// drawnPane is where a pane was last drawn and how much it holds.
type drawnPane struct {
	area tui.Rect
	// viewport is the lines shown at once, less the indicator on overflow.
	viewport, content, limit int
}

// scrollFrame is the frame's drawn panes and a pending top alignment.
type scrollFrame struct {
	drawn      map[Pane]drawnPane
	alignedTop *struct {
		pane Pane
		row  int
	}
}

// beginScrollFrame forgets where panes were drawn; a render records them.
func (a *boardApp) beginScrollFrame() {
	a.scrollFrame.drawn = map[Pane]drawnPane{}
	a.scrollFrame.alignedTop = nil
}

// alignTop places a row at the top on its next paint.
func (a *boardApp) alignTop(pane Pane, row int) {
	a.scrollFrame.alignedTop = &struct {
		pane Pane
		row  int
	}{pane, row}
	a.scrolls[pane] = row
}

// scrollOffset is the first line a pane shows, kept within its content.
func (a *boardApp) scrollOffset(pane Pane) int {
	offset := a.scrolls[pane]
	if drawn, ok := a.scrollFrame.drawn[pane]; ok {
		return min(offset, drawn.limit)
	}
	return offset
}

// scrollVisible: the pane was painted this frame with room to show lines.
func (a *boardApp) scrollVisible(pane Pane) bool {
	drawn, ok := a.scrollFrame.drawn[pane]
	return ok && !drawn.area.IsEmpty() && drawn.viewport > 0
}

// scrollViewport is the lines a pane shows at once for content lines.
func scrollViewport(area tui.Rect, content int) int {
	height := int(area.Height)
	if content > height && height > 1 {
		return height - 1
	}
	return height
}

type scrollIndicator int

const (
	indicatorOverflow scrollIndicator = iota
	indicatorTable
	indicatorExchange
)

// showExchange paints the conversation's lines; the indicator names the
// reader's paging key only when earlier content is hidden.
func (a *boardApp) showExchange(buffer *tui.Buffer, area tui.Rect, lines []tui.Line, earlierKey *string, decorate func(int, tui.Line) tui.Line) (int, int) {
	return a.paintViewport(buffer, PaneReplies, area, len(lines), indicatorExchange, earlierKey, func(body tui.Rect, offset int) {
		for index := offset; index < min(offset+int(body.Height), len(lines)); index++ {
			row := tui.NewRect(body.X, body.Y+uint16(index-offset), body.Width, 1)
			tui.PaintLeft(buffer, row, decorate(index, lines[index]))
		}
	})
}

// showLines paints lines with the overflow indicator.
func (a *boardApp) showLines(buffer *tui.Buffer, pane Pane, area tui.Rect, lines []tui.Line) (int, int) {
	return a.paintViewport(buffer, pane, area, len(lines), indicatorOverflow, nil, func(body tui.Rect, offset int) {
		for index := offset; index < min(offset+int(body.Height), len(lines)); index++ {
			tui.PaintLeft(buffer, tui.NewRect(body.X, body.Y+uint16(index-offset), body.Width, 1), lines[index])
		}
	})
}

func (a *boardApp) paintViewport(buffer *tui.Buffer, pane Pane, area tui.Rect, content int, indicator scrollIndicator, key *string, paint func(body tui.Rect, offset int)) (int, int) {
	aligned := -1
	if top := a.scrollFrame.alignedTop; top != nil && top.pane == pane && top.row < content {
		aligned = top.row
		a.scrollFrame.alignedTop = nil
	}
	var viewport int
	if indicator == indicatorTable {
		viewport = tableViewport(area)
	} else {
		extent := content
		if aligned > 0 {
			extent = max(content, aligned+int(area.Height))
		}
		viewport = scrollViewport(area, extent)
	}
	if a.scrollFrame.drawn == nil {
		a.scrollFrame.drawn = map[Pane]drawnPane{}
	}
	a.scrollFrame.drawn[pane] = drawnPane{area: area, viewport: viewport, content: content, limit: max(max(content-viewport, 0), aligned)}
	offset := a.scrollOffset(pane)
	a.scrolls[pane] = offset
	paint(tui.NewRect(area.X, area.Y, area.Width, uint16(viewport)), offset)
	if viewport >= int(area.Height) {
		return offset, viewport
	}
	above, below := offset, max(content-(offset+viewport), 0)
	row := tui.NewRect(area.X, area.Y+uint16(viewport), area.Width, 1)
	dim := a.look.role(clistyle.RoleDim)
	more := func(count int, direction tuicomponents.MoreDirection) string {
		return tuicomponents.MoreHint{}.Label(uint64(count), direction, false)
	}
	switch indicator {
	case indicatorExchange:
		var text []string
		if above > 0 {
			text = append(text, more(above, tuicomponents.MoreDirectionUp))
		}
		if below > 0 {
			text = append(text, fmt.Sprintf("↓ %d later", below))
		}
		if above > 0 && key != nil {
			text = append(text, *key)
		}
		tui.PaintLeft(buffer, row, tui.StyledLine(strings.Join(text, " · "), dim))
	case indicatorTable:
		end := min(content, offset+viewport)
		start := 0
		if content > 0 {
			start = offset + 1
		}
		tui.PaintLeft(buffer, tui.NewRect(satAdd16(row.X, 1), row.Y, satSub16(row.Width, 1), 1),
			tui.StyledLine(fmt.Sprintf("%d–%d / %d rows  ·  %s", start, end, content, more(below, tuicomponents.MoreDirectionDown)), dim))
	default:
		var parts []string
		if above > 0 {
			parts = append(parts, more(above, tuicomponents.MoreDirectionUp))
		}
		if below > 0 {
			parts = append(parts, more(below, tuicomponents.MoreDirectionDown))
		}
		tui.PaintRight(buffer, row, tui.StyledLine(strings.Join(parts, "  "), dim))
	}
	return offset, viewport
}

// scrollStep is how far a scroll moves: lines, pages (a screen less a line
// of context), or to either end.
type scrollStep struct {
	lines, pages int
	top, bottom  bool
}

// scrollBy moves a pane; before it was drawn only its position is kept.
func (a *boardApp) scrollBy(pane Pane, step scrollStep) {
	drawn, ok := a.scrollFrame.drawn[pane]
	limit := int(^uint(0) >> 1)
	if ok {
		limit = max(drawn.content-drawn.viewport, 0)
	}
	current := a.scrollOffset(pane)
	next := current
	switch {
	case step.top:
		next = 0
	case step.bottom:
		next = limit
	case step.pages != 0:
		next = max(current+step.pages*a.pageLines(pane), 0)
	default:
		next = max(current+step.lines, 0)
	}
	a.scrolls[pane] = min(next, limit)
}

// pageLines is a page of the pane: its last viewport less a line of context.
func (a *boardApp) pageLines(pane Pane) int {
	if drawn, ok := a.scrollFrame.drawn[pane]; ok {
		return max(drawn.viewport-1, 1)
	}
	return 1
}
