package ops

import (
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// openingWait is how long the first read may take before the opening frame
// says that it still waits. A store that another program holds answers no read.
const openingWait = 3 * time.Second

// opening is the time before the first view: only the opening frame stands.
type opening struct {
	since time.Time
	// said: the frame says that it waits, and which key ends the board.
	said bool
}

// quitKey is the key that ends the board now. What is typed for a carried
// terminal is no command: a q in it must not end the board and leave the rest
// of the line to the shell.
func (b *BoardSession) quitKey() string {
	if b.app.pendingTyping != nil {
		return "Ctrl-C"
	}
	return "q"
}

// drawOpening paints the opening frame, with the word about the wait when due.
// No view has set the frame clock yet, so every tick paints it again.
func (b *BoardSession) drawOpening(buffer *tui.Buffer, now time.Time) {
	if b.opening.since.IsZero() {
		b.opening.since = now
	}
	b.opening.said = now.Sub(b.opening.since) >= openingWait
	tab := b.app.tab
	paintOpening(buffer, b.app.look, &tab)
	if b.opening.said {
		paintOpeningWait(buffer, b.app.look, b.quitKey())
	}
}

// openingInput takes the input that the opening frame answers. A dialog that
// opened before the first view is not on the screen yet, so nothing reaches it.
func (b *BoardSession) openingInput(event tui.Event) bool {
	a := b.app
	if a.view != nil {
		return false
	}
	if key := event.Key; event.Kind == tui.EventKey && key.Kind != tui.KeyRelease {
		interrupt := key.Modifiers == tui.KeyModControl && key.Code == tui.CharKey('c')
		q := key.Modifiers == 0 && key.Code == tui.CharKey('q')
		if a.pendingTyping != nil {
			q, interrupt = false, interrupt && b.opening.said
		} else if !b.opening.said && (a.input != nil || a.searching) {
			q = false
		}
		if q || interrupt {
			a.quit = true
			return true
		}
	}
	return a.pendingTyping == nil && a.modalOpen() &&
		(event.Kind == tui.EventKey || event.Kind == tui.EventPaste || event.Kind == tui.EventMouse)
}

// paintOpeningWait says, in the body of the opening frame, that the first read
// still waits, that it goes on by itself, and which key ends the board.
func paintOpeningWait(buffer *tui.Buffer, look Look, quit string) {
	area := buffer.Area
	if area.IsEmpty() {
		return
	}
	_, _, body, footer := workspaceBands(area)
	y, end := body.Y, footer.Y
	if area.Height < 4 {
		y, end = area.Bottom()-1, area.Bottom()
	}
	for i, text := range []string{
		" ⠋ Still waiting for TMT's data · " + quit + " quits",
		"   Another program may be using it. The board goes on by itself.",
	} {
		row := tui.NewRect(area.X, y+uint16(i), area.Width, 1)
		if row.Y >= end {
			return
		}
		tui.PaintLeft(buffer, row, tui.StyledLine(text, look.role(clistyle.RoleMuted)))
	}
}
