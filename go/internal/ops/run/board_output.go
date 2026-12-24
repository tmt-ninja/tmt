package run

import (
	"fmt"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/ops"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

type boardOutput struct {
	previous   *tui.Buffer
	updates    []tui.CellUpdate
	links      map[tui.Position]string
	caret      *ops.Caret
	hyperlinks bool
}

func (o *boardOutput) paint(b *ops.BoardSession, frame *tui.Buffer) string {
	var text strings.Builder
	if o.previous == nil || o.previous.Area != frame.Area {
		text.WriteString("\x1b[2J")
		o.previous = nil
		o.updates = nil
	}
	var links map[tui.Position]string
	if o.hyperlinks {
		links = b.TerminalLinks()
		// A changed target or removal also needs a repaint when its label
		// is unchanged. Invalidate only the affected cells.
		if o.previous != nil {
			for _, spans := range []map[tui.Position]string{o.links, links} {
				for pos := range spans {
					if o.links[pos] != links[pos] {
						o.previous.At(pos.X, pos.Y).Symbol = ""
					}
				}
			}
		}
	}
	updates := appendBoardDiff(o.updates, o.previous, frame)
	writeLinkedUpdates(&text, updates, links)
	// Keep the storage until resize, without retaining old cell strings.
	clear(updates)
	o.updates = updates[:0]
	o.previous, o.links = frame, links
	return o.finish(&text, b.Cursor())
}

func (o *boardOutput) spinner(update tui.CellUpdate) string {
	cell := o.previous.At(update.X, update.Y)
	if *cell == update.Cell {
		return ""
	}
	*cell = update.Cell
	var text strings.Builder
	writeLinkedUpdates(&text, []tui.CellUpdate{update}, o.links)
	return o.finish(&text, o.caret)
}

func (o *boardOutput) finish(text *strings.Builder, pos *ops.Caret) string {
	if pos != nil && (text.Len() != 0 || o.caret == nil || *pos != *o.caret) {
		show := "\x1b[?25l"
		if pos.Shown {
			show = "\x1b[?25h"
		}
		fmt.Fprintf(text, "\x1b[%d;%dH%s", pos.Y+1, pos.X+1, show)
	} else if pos == nil && o.caret != nil {
		text.WriteString("\x1b[?25l")
	}
	o.caret = pos
	return text.String()
}

// A working indicator usually changes just one row. Skip width decoding
// on equal rows, but diff the entire changed row so wide glyphs, links
// invalidated above and cells uncovered by a shorter label still repaint.
func appendBoardDiff(updates []tui.CellUpdate, previous, frame *tui.Buffer) []tui.CellUpdate {
	if previous == nil || previous.Area != frame.Area {
		return tui.AppendDiff(updates, previous, frame)
	}
	row := frame.Area
	row.Height = 1
	for y := range frame.Area.Height {
		row.Y = frame.Area.Y + y
		start := int(y) * int(row.Width)
		end := start + int(row.Width)
		a, b := previous.Content[start:end], frame.Content[start:end]
		if !slices.Equal(a, b) {
			updates = tui.AppendDiff(updates, &tui.Buffer{Area: row, Content: a}, &tui.Buffer{Area: row, Content: b})
		}
	}
	return updates
}

func writeLinkedUpdates(out *strings.Builder, updates []tui.CellUpdate, links map[tui.Position]string) {
	for len(updates) > 0 {
		open := links[tui.Position{X: updates[0].X, Y: updates[0].Y}]
		n := len(updates)
		if len(links) > 0 {
			for i := 1; i < len(updates); i++ {
				if links[tui.Position{X: updates[i].X, Y: updates[i].Y}] != open {
					n = i
					break
				}
			}
		}
		out.WriteString(open)
		tui.WriteUpdates(out, updates[:n])
		if open != "" {
			out.WriteString("\x1b]8;;\x1b\\")
		}
		updates = updates[n:]
	}
}
