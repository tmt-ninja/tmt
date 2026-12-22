package ops

import (
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// panelSurface is an area of a painted frame as text.
type panelSurface struct {
	id   string
	area tui.Rect
	text string
}

// snapshotSurface reads the painted cells of area as text.
func snapshotSurface(buffer *tui.Buffer, id string, area tui.Rect) panelSurface {
	rows := make([]string, 0, area.Height)
	for y := area.Y; y < area.Bottom(); y++ {
		var line strings.Builder
		for x := area.X; x < area.Right(); {
			symbol := buffer.At(x, y).Symbol
			line.WriteString(symbol)
			x += uint16(max(clistyle.DisplayWidth(symbol), 1))
		}
		rows = append(rows, strings.TrimRight(line.String(), " "))
	}
	return panelSurface{id: id, area: area, text: strings.Join(rows, "\n")}
}
