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

// lateDialog is a dialog that a finished read opened, not a key or a click.
type lateDialog struct {
	open bool
	// itself: nobody asked for it, so for a moment a q still means the board.
	itself bool
	// seen is when a frame first showed it.
	seen time.Time
}

// openedItself notes that the dialog which a read has just opened was not asked for.
func (a *boardApp) openedItself() { a.late.itself = true }

// applyBehindKeys applies a finished read and notes the dialog that it opens.
func (a *boardApp) applyBehindKeys(event BoardEvent) {
	before := a.modalOpen()
	if !before {
		a.late = lateDialog{}
	}
	a.Apply(event)
	if !before && a.modalOpen() {
		a.late.open = true
	}
}

// lateDrawn notes that a whole frame was painted.
func (a *boardApp) lateDrawn(now time.Time) {
	if a.late.open && a.late.seen.IsZero() {
		a.late.seen = now
	}
}

// tooNew: the dialog that a read opened is not painted yet, or nobody can have
// noticed it.
func (a *boardApp) tooNew(now time.Time) bool {
	late := &a.late
	if late.open && (!a.modalOpen() || !late.seen.IsZero() && (!late.itself || now.Sub(late.seen) >= typingGap)) {
		*late = lateDialog{}
	}
	return late.open && !a.isFramed() && !a.typingHere()
}

// openingInput takes the input that the opening frame answers. Nothing reaches
// a dialog that is not on the screen yet. One that has just come up by itself
// takes every key but a q, which was meant for the board.
func (b *BoardSession) openingInput(event tui.Event) bool {
	a := b.app
	if a.view != nil && !a.tooNew(time.Now()) {
		return false
	}
	if key := event.Key; event.Kind == tui.EventKey && key.Kind != tui.KeyRelease {
		interrupt := key.Modifiers == tui.KeyModControl && key.Code == tui.CharKey('c')
		q := key.Modifiers == 0 && key.Code == tui.CharKey('q')
		if a.pendingTyping != nil {
			q, interrupt = false, interrupt && b.opening.said
		} else if a.view != nil {
			action := a.bindings()["q"]
			q = q && a.input == nil && !a.searching && action != nil && uiIs(action, "Quit")
		} else if !b.opening.said && (a.input != nil || a.searching) {
			q = false
		}
		if q || interrupt {
			a.quit = true
			return true
		}
	}
	return a.pendingTyping == nil && a.modalOpen() && (a.view == nil || a.late.seen.IsZero()) &&
		(event.Kind == tui.EventKey || event.Kind == tui.EventPaste || event.Kind == tui.EventMouse && event.Mouse.Kind != tui.MouseMoved)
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
