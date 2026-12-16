package run

import (
	"fmt"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/ops"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

type boardOutput struct {
	previous   *tui.Buffer
	updates    []tui.CellUpdate
	links      map[tui.Position]string
	caret      *tui.Position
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
	updates := tui.AppendDiff(o.updates, o.previous, frame)
	writeLinkedUpdates(&text, updates, links)
	// Keep the storage until resize, without retaining old cell strings.
	clear(updates)
	o.updates = updates[:0]
	o.previous, o.links = frame, links
	pos := b.Cursor()
	if pos != nil && (text.Len() != 0 || o.caret == nil || *pos != *o.caret) {
		fmt.Fprintf(&text, "\x1b[%d;%dH\x1b[?25h", pos.Y+1, pos.X+1)
	} else if pos == nil && o.caret != nil {
		text.WriteString("\x1b[?25l")
	}
	o.caret = pos
	return text.String()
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
