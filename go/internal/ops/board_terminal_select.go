package ops

import (
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
	"github.com/tmt-ninja/tmt/go/internal/vt100"
)

// A member's terminal takes the pointer and the keys the same way framed
// and in the right panel: scrolling back, selecting, and what the program
// asked to receive itself.

const (
	// clickAgain is how soon a press on the same cell counts as one more.
	clickAgain = 500 * time.Millisecond
	wheelLines = 3
	allLines   = 1 << 30
)

// clickCounter counts presses on one cell, up to three.
type clickCounter struct {
	at    tui.Position
	when  time.Time
	count int
}

func (c *clickCounter) press(at tui.Position, now time.Time) int {
	since := now.Sub(c.when)
	if c.at != at || since < 0 || since > clickAgain || c.count >= 3 {
		c.count = 0
	}
	c.at, c.when, c.count = at, now, c.count+1
	return c.count
}

// lineCell is a cell of the stream's screen, its line by number, so the
// place stays on its text while lines scroll off.
type lineCell struct {
	column uint16
	line   int
}

func (c lineCell) before(other lineCell) bool {
	return c.line < other.line || c.line == other.line && c.column < other.column
}

// terminalSelection runs from the first cell through the last, both taken.
type terminalSelection struct {
	anchor, head lineCell
	dragging     bool
	// text is what a finished selection holds. The highlight goes away when
	// its cells stop reading this.
	text string
}

func (s *terminalSelection) ends() (first, last lineCell) {
	if s.head.before(s.anchor) {
		return s.head, s.anchor
	}
	return s.anchor, s.head
}

func (s *terminalSelection) has(cell lineCell) bool {
	first, last := s.ends()
	return !cell.before(first) && !last.before(cell)
}

// lineCells is a numbered line of the open stream: from the shown screen,
// else from the lines the stream keeps.
func (t *terminalTab) lineCells(number int) ([]vt100.Cell, bool) {
	if t.open == nil {
		return nil, false
	}
	if screen := t.open.view.screen; screen != nil {
		if row := number - screen.Top; row >= 0 && row < int(screen.Rows) {
			start := row * int(screen.Cols)
			if start+int(screen.Cols) <= len(screen.Cells) {
				return screen.Cells[start : start+int(screen.Cols)], true
			}
		}
	}
	return t.open.stream.Line(number)
}

// selectedText is the selected cells as text, trailing blanks cut.
func (t *terminalTab) selectedText() string {
	if t.selection == nil {
		return ""
	}
	first, last := t.selection.ends()
	var rows []string
	for number := first.line; number <= last.line; number++ {
		cells, ok := t.lineCells(number)
		if !ok {
			// The line is gone; so is the selection's text.
			return ""
		}
		from, to := 0, len(cells)
		if number == first.line {
			from = min(int(first.column), to)
		}
		if number == last.line {
			to = min(int(last.column)+1, to)
		}
		rows = append(rows, tui.LineText(cells[from:max(from, to)]))
	}
	text := strings.Join(rows, "\n")
	if strings.TrimSpace(text) == "" {
		return ""
	}
	return text
}

// checkSelection drops a finished selection once its cells changed.
func (t *terminalTab) checkSelection() {
	if s := t.selection; s != nil && !s.dragging && t.selectedText() != s.text {
		t.selection = nil
	}
}

func (t *terminalTab) paintSelection(buffer *tui.Buffer, area tui.Rect, screen *programScreen, style tui.Style) {
	if t.selection == nil || t.selection.dragging && t.selection.anchor == t.selection.head {
		return
	}
	for row := range min(screen.Rows, area.Height) {
		for column := range min(screen.Cols, area.Width) {
			if t.selection.has(lineCell{column, screen.Top + int(row)}) {
				buffer.At(area.X+column, area.Y+row).SetStyle(style)
			}
		}
	}
}

// scroll moves the view of the kept lines, back when positive.
func (t *terminalTab) scroll(lines int) {
	defer func() { t.lifted = lines > 0 || t.scrolledBack() }()
	if t.open == nil {
		return
	}
	if screen := t.open.stream.Scroll(lines); screen != nil {
		t.showScreen(screen)
	}
}

// showScreen takes a newer screen; one read before a scroll arrives late.
func (t *terminalTab) showScreen(screen *programScreen) {
	if shown := t.open.view.screen; shown != nil && screen.serial < shown.serial {
		return
	}
	t.open.view.screen = screen
	t.checkSelection()
}

func (t *terminalTab) scrolledBack() bool {
	return t.open != nil && t.open.view.screen != nil && t.open.view.screen.Scrolled > 0
}

func (t *terminalTab) live() bool {
	return t.open != nil && t.open.view.condition.kind == conditionLive
}

// clickSelect selects the word (2) or the line (3) at cell.
func (t *terminalTab) clickSelect(cell lineCell, count int) bool {
	cells, ok := t.lineCells(cell.line)
	if !ok {
		return false
	}
	var units []tui.EditorCell
	for column, each := range cells {
		if each.Continuation {
			continue
		}
		width, text := 1, each.Text
		if each.Wide {
			width = 2
		}
		if text == "" {
			text = " "
		}
		units = append(units, tui.EditorCell{Text: text, Column: column, Width: width})
	}
	first, last, ok := tui.WordCells(units, int(cell.column), count)
	if !ok {
		return false
	}
	t.selection = &terminalSelection{
		anchor: lineCell{uint16(units[first].Column), cell.line},
		head:   lineCell{uint16(units[last].Column + units[last].Width - 1), cell.line},
	}
	return true
}

// terminalPointer is a pointer event over the terminal painted in area. A
// program that takes the mouse gets it, unless Shift or Alt is held or the
// view is scrolled back; otherwise the wheel scrolls and a drag selects.
// focused: the program has the keys, so it may have the pointer too.
func (a *boardApp) terminalPointer(event tui.MouseEvent, area tui.Rect, focused bool, now time.Time) {
	t := &a.terminal
	if t.open == nil || t.open.view.screen == nil || area.IsEmpty() {
		return
	}
	screen := t.open.view.screen
	inside := area.Contains(tui.Position{X: event.Column, Y: event.Row})
	column := min(max(event.Column, area.X), area.Right()-1) - area.X
	row := min(max(event.Row, area.Y), area.Bottom()-1) - area.Y
	selecting := t.selection != nil && t.selection.dragging
	wheel := event.Kind == tui.MouseScrollUp || event.Kind == tui.MouseScrollDown
	own := event.Modifiers.Intersects(tui.KeyModShift | tui.KeyModAlt)
	mouse := screen.Modes.Mouse != vt100.MouseOff
	takes := focused && !a.noProgram() && !selecting && !t.scrolledBack() && (mouse && !own || !mouse && wheel && screen.Modes.AlternateScreen)
	if takes || t.pressed {
		// A press that began inside goes on outside, up to its release.
		if t.live() && (inside || t.pressed) {
			switch event.Kind {
			case tui.MouseDown:
				t.selection, t.pressed = nil, true
			case tui.MouseUp:
				t.pressed = false
			}
			a.sendTerminalBytes(tui.TerminalMouseBytes(event, column, row, screen.Modes))
		}
		return
	}
	cell := lineCell{column, screen.Top + int(row)}
	switch {
	case wheel && inside:
		lines := wheelLines
		if event.Kind == tui.MouseScrollDown {
			lines = -lines
		}
		t.scroll(lines)
	case left(event, tui.MouseDown) && inside:
		count := t.clicks.press(tui.Position{X: event.Column, Y: event.Row}, now)
		t.selection = nil
		if count > 1 && t.clickSelect(cell, count) {
			t.selection.dragging = true
			a.finishTerminalSelection()
			return
		}
		t.selection = &terminalSelection{anchor: cell, head: cell, dragging: true}
	case left(event, tui.MouseDrag) && selecting:
		t.selection.head = cell
	case left(event, tui.MouseUp) && selecting:
		t.selection.head = cell
		if t.selection.anchor == cell {
			t.selection = nil
			return
		}
		a.finishTerminalSelection()
	}
}

func (a *boardApp) finishTerminalSelection() {
	t := &a.terminal
	t.selection.dragging = false
	t.selection.text = t.selectedText()
	a.copyTerminalSelection()
}

// copyTerminalSelection copies the selected text, if there is any.
func (a *boardApp) copyTerminalSelection() bool {
	t := &a.terminal
	if t.selection == nil || t.selection.text == "" {
		return false
	}
	a.copyJob(t.selection.text, copySelection)
	return true
}

// terminalKey is a key for the focused terminal's program. Ctrl-C copies
// only while text is selected and interrupts otherwise. Cmd chords are the
// board's, because a program would see only the letter; the other Ctrl keys
// are the program's.
func (a *boardApp) terminalKey(key tui.KeyEvent) {
	t := &a.terminal
	if a.terminalHistoryKey(key) {
		return
	}
	command := key.Modifiers.Contains(tui.KeyModSuper)
	if chord, ok := tui.EditChord(key); ok && (command || chord.Code.Kind == tui.KeyCopy && key.Modifiers.Contains(tui.KeyModControl)) {
		switch chord.Code.Kind {
		case tui.KeyCopy, tui.KeyCut:
			if a.copyTerminalSelection() {
				t.selection = nil
				return
			}
		case tui.KeyPasteClipboard:
			a.pasteClipboard()
		case tui.KeySelectAll:
			a.selectTerminalScreen()
		}
		if command {
			return
		}
	}
	a.typeTerminalBytes(tui.TerminalKeyBytes(key, t.modes()))
}

// typeTerminalBytes sends typed or pasted input: the view returns to the
// live screen and a selection ends.
func (a *boardApp) typeTerminalBytes(data []byte) {
	if len(data) == 0 {
		return
	}
	a.terminal.selection = nil
	if a.terminal.scrolledBack() {
		a.terminal.scroll(-allLines)
	}
	a.sendTerminalBytes(data)
}

// terminalHistoryKey: Shift+PgUp, PgDn, Home and End move through the kept
// lines; a full-screen program keeps them.
func (a *boardApp) terminalHistoryKey(key tui.KeyEvent) bool {
	t := &a.terminal
	if key.Modifiers != tui.KeyModShift || t.open == nil || t.open.view.screen == nil || t.modes().AlternateScreen && !a.noProgram() {
		return false
	}
	page := max(int(t.open.view.screen.Rows)-1, 1)
	switch key.Code.Kind {
	case tui.KeyPageUp:
		t.scroll(page)
	case tui.KeyPageDown:
		t.scroll(-page)
	case tui.KeyHome:
		t.scroll(allLines)
	case tui.KeyEnd:
		t.scroll(-allLines)
	default:
		return false
	}
	return true
}

func (a *boardApp) selectTerminalScreen() {
	t := &a.terminal
	if t.open == nil || t.open.view.screen == nil {
		return
	}
	screen := t.open.view.screen
	last := screen.Rows - 1
	for last > 0 && screen.RowText(last) == "" {
		last--
	}
	t.selection = &terminalSelection{anchor: lineCell{0, screen.Top}, head: lineCell{screen.Cols - 1, screen.Top + int(last)}}
	if t.selection.text = t.selectedText(); t.selection.text == "" {
		t.selection = nil
	}
}

// composerDrag extends the selection a press in the composer began; the
// release copies it.
func (a *boardApp) composerDrag(event tui.MouseEvent) bool {
	input := a.input
	if input == nil || !input.dragging {
		return false
	}
	switch {
	case left(event, tui.MouseDrag) && a.inputViewport != nil:
		area := *a.inputViewport
		skip := input.text.Layout(area.Width).Reveal(0, area.Height)
		// Above the first or below the last row moves one line on.
		row := min(max(int(event.Row)-int(area.Y), -1), int(area.Height))
		input.text.Place(area.Width, skip+row, max(int(event.Column)-int(area.X), 0), true)
	case left(event, tui.MouseUp):
		input.dragging = false
		if picked := input.text.Selection(); !picked.IsEmpty() {
			a.copyJob(input.text.String()[picked.Start:picked.End], copySelection)
		}
	default:
		return false
	}
	return true
}

// editChord gives C, X, V and A with Cmd or Ctrl to the text field that has
// the keys, whichever surface shows it. It answers false when no field took
// the chord, so the key keeps its other meaning.
func (a *boardApp) editChord(key tui.KeyEvent) bool {
	chord, ok := tui.EditChord(key)
	if !ok {
		return false
	}
	a.routeKey(chord)
	switch result := chord.Edit; {
	case result.Paste:
		a.pasteClipboard()
	case result.Copied != "":
		a.copyJob(result.Copied, copySelection)
	}
	if chord.Edit.Taken {
		return true
	}
	// Cmd with a letter is never the bare letter's command.
	if key.Modifiers.Contains(tui.KeyModSuper) {
		name, named := eventName(key)
		return !named || a.bindings()[name] == nil
	}
	return false
}

// pasteClipboard pastes the clipboard where keys go now, unless the keys
// went elsewhere while it was read.
func (a *boardApp) pasteClipboard() {
	type place struct {
		input            *boardInput
		framed, typing   string
		searching, modal bool
	}
	here := func() place {
		p := place{input: a.input, searching: a.searching, modal: a.modalOpen()}
		p.framed, _ = a.terminal.framedIdentity()
		p.typing, _ = a.typingInto()
		return p
	}
	from := here()
	a.submit("Pasting…", func(*Core) func(*boardApp) {
		text, err := readClipboard(tmuxSocket())
		return func(a *boardApp) {
			a.notice = nil
			switch {
			case err != nil:
				a.notice = &boardNotice{text: err.Error(), failed: true}
			case text == "":
				a.say("The clipboard has no text.")
			case here() == from:
				a.paste(text)
			}
		}
	})
}
