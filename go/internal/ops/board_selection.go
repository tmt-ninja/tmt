package ops

import (
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Selection of the rendered transcript (conversation/source.rs, menu.rs):
// drag, double- or triple-click or Shift+arrows select the conversation's
// text; the release copies it, and the Selection menu beside it offers
// Quote, Copy and Add to checklist. A copy is the Markdown its messages were
// written as (board_copy_map.go). Frozen task-field cells join with the
// checklist surfaces.

type selectionEntry int

const (
	entryQuote selectionEntry = iota
	entryCopy
	entryNote
)

const (
	selectionMenuTitle = "Selection"
	selectionMenuHint  = "Esc clears"
)

var selectionEntries = []struct {
	entry     selectionEntry
	key, word string
}{{entryQuote, "q›", "Quote"}, {entryCopy, "y ", "Copy"}, {entryNote, "n ", "Add to checklist"}}

// selectionMenu is the painted box and its entry lines of the last frame.
type selectionMenu struct {
	bounds, quote, copy, note tui.Rect
}

func (m *selectionMenu) entryAt(at tui.Position) (selectionEntry, bool) {
	switch {
	case m.quote.Contains(at):
		return entryQuote, true
	case m.copy.Contains(at):
		return entryCopy, true
	case m.note.Contains(at):
		return entryNote, true
	}
	return 0, false
}

func selectionMenuWidth() uint16 {
	lines := clistyle.DisplayWidth(selectionMenuHint)
	for _, entry := range selectionEntries {
		lines = max(lines, clistyle.DisplayWidth(entry.key+" "+entry.word))
	}
	return uint16(max(lines+4, clistyle.DisplayWidth(selectionMenuTitle)+4))
}

func selectionMenuHeight() uint16 { return uint16(len(selectionEntries) + 3) }

// placeSelectionMenu puts the box at the selection end, flipped left near the
// right edge; below the end, or above the first selected row near the bottom.
// It stays inside pane, else frame.
func placeSelectionMenu(pane, frame tui.Rect, end [2]uint16, first uint16) *tui.Rect {
	width, height := selectionMenuWidth(), selectionMenuHeight()
	for _, bound := range []tui.Rect{pane, frame} {
		if bound.Width < width {
			continue
		}
		x := max(end[0], bound.X)
		if end[0]+width > bound.Right() {
			x = max(satSub16(end[0], width), bound.X)
		}
		if below := end[1] + 1; below+height <= bound.Bottom() {
			rect := tui.NewRect(x, below, width, height)
			return &rect
		}
		if first >= bound.Y+height {
			rect := tui.NewRect(x, first-height, width, height)
			return &rect
		}
	}
	return nil
}

func (a *boardApp) paintSelectionMenu(buffer *tui.Buffer, pane tui.Rect, end [2]uint16, first uint16) *selectionMenu {
	bounds := placeSelectionMenu(pane, buffer.Area, end, first)
	if bounds == nil {
		return nil
	}
	look := a.look
	modal := tui.Modal{Title: selectionMenuTitle, Placement: tui.PlacementBody}
	areas := modal.Areas(*bounds, [2]uint16{bounds.Width, bounds.Height}, false, false)
	modal.Paint(areas, buffer, look.Theme, look.Depth)
	inner := tui.NewRect(bounds.X+1, bounds.Y+1, bounds.Width-2, bounds.Height-2)
	canNote := a.conversationChecklistKey() != nil && !a.loading
	var lines []tui.Rect
	for index, entry := range selectionEntries {
		line := tui.NewRect(inner.X, inner.Y+uint16(index), inner.Width, 1)
		label := entry.key + " " + entry.word
		text := label + strings.Repeat(" ", max(int(inner.Width)-2-clistyle.DisplayWidth(label), 0))
		row := tui.ButtonRow{Theme: look.Theme, Depth: look.Depth, Align: clistyle.AlignLeft, Active: !a.modalOpen() && !a.searching}
		painted := row.Paint(buffer, line, []tui.Button{tui.SecondaryButton(text).WithEnabled(entry.entry != entryNote || canNote).WithIdle(tui.Style{})})
		if len(painted) == 0 || painted[0] == nil {
			return nil
		}
		lines = append(lines, *painted[0])
	}
	tui.PaintLeft(buffer, tui.NewRect(inner.X+1, inner.Y+uint16(len(selectionEntries)), inner.Width-1, 1), tui.StyledLine(selectionMenuHint, look.role(clistyle.RoleDim)))
	menu := &selectionMenu{bounds: *bounds, quote: lines[0], copy: lines[1]}
	if canNote {
		menu.note = lines[2]
	}
	return menu
}

// selectionSurface is the transcript as this frame painted it.
type selectionSurface struct {
	area   tui.Rect
	target OpsTarget
	rows   []string
}

type selectionClick struct {
	target OpsTarget
	area   tui.Rect
	point  tui.Position
	at     time.Time
	count  int
}

// selectionSnapshot copies the painted viewport into one backing string.
func selectionSnapshot(buffer *tui.Buffer, area tui.Rect, target OpsTarget) selectionSurface {
	rows := make([]string, 0, area.Height)
	var text strings.Builder
	text.Grow(int(area.Width) * int(area.Height))
	for y := area.Y; y < area.Bottom(); y++ {
		start := text.Len()
		for x := area.X; x < area.Right(); {
			symbol := buffer.At(x, y).Symbol
			text.WriteString(symbol)
			// A single ASCII byte consumes one cell. Wide clusters skip
			// their continuation cells just as they do during painting.
			if len(symbol) == 1 && symbol[0] < 0x80 {
				x++
			} else {
				x += uint16(max(clistyle.DisplayWidth(symbol), 1))
			}
		}
		rows = append(rows, strings.TrimRight(text.String()[start:], " "))
	}
	return selectionSurface{area: area, target: target, rows: rows}
}

// displayed is what the frame shows of the transcript from offset: the rows
// above the scroll indicator, no more than it holds.
func (s selectionSurface) displayed(content, offset int) []string {
	rows := min(scrollViewport(s.area, content), max(content-offset, 0), len(s.rows))
	return s.rows[:max(rows, 0)]
}

// clickRange is the cell columns of the clicked word (2) or painted line (3).
func clickRange(row string, width uint16, column, count int) (int, int, bool) {
	editor := tui.NewEditor(row)
	layout := editor.Layout(width)
	if len(*layout.Lines) == 0 {
		return 0, 0, false
	}
	cells := (*layout.Lines)[0].Cells
	index := -1
	for at, cell := range cells {
		if column >= cell.Column && column < cell.Column+cell.Width {
			index = at
			break
		}
	}
	if index < 0 {
		return 0, 0, false
	}
	if count == 3 {
		last := cells[len(cells)-1]
		return cells[0].Column, last.Column + last.Width, true
	}
	blank := func(cell tui.EditorCell) bool { return strings.TrimSpace(cell.Text) == "" }
	word := func(cell tui.EditorCell) bool {
		for _, r := range cell.Text {
			return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r)
		}
		return false
	}
	if blank(cells[index]) {
		return 0, 0, false
	}
	kind := word(cells[index])
	first, last := index, index
	for first > 0 && word(cells[first-1]) == kind && !blank(cells[first-1]) {
		first--
	}
	for last+1 < len(cells) && word(cells[last+1]) == kind && !blank(cells[last+1]) {
		last++
	}
	return cells[first].Column, cells[last].Column + cells[last].Width, true
}

func (a *boardApp) activeRendered(key sessionKey) *renderedTranscript {
	state := &a.conversation
	if state.active == nil || *state.active != key {
		return nil
	}
	if session := state.sessions[key]; session != nil {
		return session.rendered
	}
	return nil
}

// selectionPassage is what a copy or quote carries: the messages' source.
func (a *boardApp) selectionPassage(selection *anchoredSelection) (string, bool) {
	if session := a.conversation.sessions[selection.key]; session != nil && session.rendered != nil && selection.attachedTo(session.rendered) {
		return selection.source(&session.rendered.copy)
	}
	return selection.selected()
}

// paintSelection highlights the selection over the finished frame and
// paints its menu; a selection whose text is gone ends.
func (a *boardApp) paintSelection(buffer *tui.Buffer) {
	state := &a.conversation
	state.surface = nil
	if state.selection != nil {
		state.selection.control = nil
	}
	if a.modalOpen() || a.searching || a.input != nil && a.input.draftKey == nil {
		return
	}
	target, area := a.conversationTarget(), state.responseArea
	if target == nil || area == nil {
		return
	}
	clipped := area.Intersect(buffer.Area)
	if clipped.IsEmpty() {
		return
	}
	surface := selectionSnapshot(buffer, clipped, *target)
	state.surface = &surface
	selection := state.selection
	if selection == nil || selection.target != *target {
		return
	}
	rendered := a.activeRendered(selection.key)
	if rendered == nil || !selection.resolve(rendered) {
		state.selection = nil
		return
	}
	offset := a.scrollOffset(PaneReplies)
	style := a.look.selection()
	first, last := selection.lines()
	var end *[2]uint16
	var firstRow *uint16
	for row, text := range surface.displayed(len(rendered.mapped.lines), offset) {
		line := offset + row
		if line < first || line > last || rendered.copy.isChrome(line) {
			continue
		}
		selection.capture(line, text)
		for _, cell := range selection.highlights(line, text) {
			y, x := clipped.Y+uint16(row), clipped.X+uint16(cell[0])
			for column := x; column < min(x+uint16(cell[1]), clipped.Right()); column++ {
				buffer.At(column, y).SetStyle(style)
			}
			if firstRow == nil {
				firstRow = &y
			}
			end = &[2]uint16{x + uint16(cell[1]), y}
		}
	}
	if end != nil {
		selection.control = a.paintSelectionMenu(buffer, clipped, *end, *firstRow)
	}
}

// selectionOutsidePress ends the selection on a press outside the transcript and its menu.
func (a *boardApp) selectionOutsidePress(event tui.MouseEvent) {
	state := &a.conversation
	if !left(event, tui.MouseDown) || state.selection == nil {
		return
	}
	at := tui.Position{X: event.Column, Y: event.Row}
	inside := state.responseArea != nil && state.responseArea.Contains(at)
	if !inside && (state.selection.control == nil || !state.selection.control.bounds.Contains(at)) {
		state.selection = nil
	}
}

func (a *boardApp) selectionAuthor(selection *anchoredSelection) string {
	first, last := selection.lines()
	name := "agent"
	if held, ok := Str(a.targetRow(selection.target).Get("name")); ok {
		name = held
	}
	names := map[string]bool{}
	for line := first; line <= last; line++ {
		names[a.authorAt(selection.key, name, line)] = true
	}
	if len(names) == 1 {
		for author := range names {
			return author
		}
	}
	return "selection"
}

// authorAt is who wrote transcript line line.
func (a *boardApp) authorAt(key sessionKey, name string, line int) string {
	session := a.conversation.sessions[key]
	if session == nil || session.rendered == nil || line >= len(session.rendered.mapped.sources) {
		return name
	}
	rendered := session.rendered
	source := rendered.mapped.sources[line]
	if source < len(rendered.anchorSources) {
		original := rendered.anchorSources[source]
		if span := rendered.answerAt(original); span != nil && span.source != nil {
			if author, ok := a.quoteAuthor(span.source.lead); ok {
				return author
			}
			return name
		}
	}
	if source < len(rendered.authors) && rendered.authors[source] != "" {
		return rendered.authors[source]
	}
	return name
}

// selectionKey is a key on the focused transcript: Shift+movement selects,
// Esc clears, y copies, q or Enter quotes, n adds to the checklist.
func (a *boardApp) selectionKey(key tui.KeyEvent) bool {
	if pane, ok := a.focusedPane(); !ok || pane != PaneReplies || a.searching || a.input != nil {
		return false
	}
	state := &a.conversation
	if key.Code == tui.CharKey('@') && key.Modifiers == 0 {
		state.selection = nil
		return false
	}
	mods := key.Modifiers &^ tui.KeyModShift
	movement := false
	switch key.Code.Kind {
	case tui.KeyLeft, tui.KeyRight, tui.KeyUp, tui.KeyDown, tui.KeyHome, tui.KeyEnd:
		movement = true
	case tui.KeyChar:
		switch key.Code.Char {
		case 'a', 'A', 'e', 'E':
			movement = mods == tui.KeyModControl
		case 'b', 'B', 'f', 'F':
			movement = mods == tui.KeyModAlt
		}
	}
	if movement && key.Modifiers.Contains(tui.KeyModShift) {
		target := a.conversationTarget()
		surface := state.surface
		if target == nil || surface == nil || surface.target != *target || state.active == nil {
			return false
		}
		rendered := a.activeRendered(*state.active)
		if rendered == nil {
			return false
		}
		offset := a.scrollOffset(PaneReplies)
		painted := surface.displayed(len(rendered.mapped.lines), offset)
		if state.selection == nil {
			for row, text := range painted {
				if !rendered.copy.isChrome(offset + row) {
					state.selection = startAnchored(*target, *state.active, surface.area.Width, rendered, offset+row, 0, text, false)
					break
				}
			}
			if state.selection == nil {
				return false
			}
		}
		if rendered = a.activeRendered(state.selection.key); rendered == nil {
			return false
		}
		state.selection.keyEvent(key, rendered, offset, painted)
		return true
	}
	selection := state.selection
	if selection == nil {
		return false
	}
	if key.Code.Kind == tui.KeyEsc {
		state.selection = nil
		return true
	}
	passage, ok := a.selectionPassage(selection)
	if !ok || key.Modifiers != 0 {
		return false
	}
	switch {
	case key.Code == tui.CharKey('y'):
		a.runSelectionEntry(entryCopy, passage)
	case key.Code == tui.CharKey('n'):
		a.runSelectionEntry(entryNote, passage)
	case key.Code == tui.CharKey('q') || key.Code.Kind == tui.KeyEnter:
		a.runSelectionEntry(entryQuote, passage)
	default:
		return false
	}
	return true
}

// selectionMenuMouse is a press on the menu: an entry runs; the box takes it.
func (a *boardApp) selectionMenuMouse(event tui.MouseEvent) bool {
	selection := a.conversation.selection
	if !left(event, tui.MouseDown) || selection == nil || selection.control == nil {
		return false
	}
	at := tui.Position{X: event.Column, Y: event.Row}
	entry, ok := selection.control.entryAt(at)
	if !ok {
		return selection.control.bounds.Contains(at)
	}
	if passage, ok := a.selectionPassage(selection); ok {
		a.runSelectionEntry(entry, passage)
		return true
	}
	return false
}

func (a *boardApp) runSelectionEntry(entry selectionEntry, passage string) {
	selection := a.conversation.selection
	if selection == nil {
		return
	}
	switch entry {
	case entryCopy:
		a.copyJob(passage, copySelection)
	case entryNote:
		if target := a.conversationTarget(); target == nil || *target != selection.target {
			a.say("The conversation changed; select the text again.")
			return
		}
		key := a.conversationChecklistKey()
		if key == nil {
			a.say("Select a squad member to add to checklist.")
			return
		}
		var source noteSource
		if session := a.conversation.sessions[selection.key]; session != nil && session.rendered != nil && selection.attachedTo(session.rendered) {
			first, last := selection.lines()
			source = session.rendered.selectedSource(first, last)
		}
		a.addToNotes(notesSeed{key: *key, actor: a.view.meID, kind: noteTodo, title: singleLine(passage), source: source})
		if a.notesOverlay != nil {
			a.conversation.selection = nil
		}
	case entryQuote:
		author := a.selectionAuthor(selection)
		target := selection.target
		a.conversation.selection = nil
		if current := a.conversationTarget(); current == nil || *current != target {
			a.say("This member is no longer available; draft retained.")
			return
		}
		a.addChatQuote(author, passage)
	}
}

// selectionMouse starts, extends and finishes a transcript selection.
func (a *boardApp) selectionMouse(event tui.MouseEvent, now time.Time) bool {
	if a.searching {
		return false
	}
	state := &a.conversation
	at := tui.Position{X: event.Column, Y: event.Row}
	switch {
	case left(event, tui.MouseDown):
		surface := state.surface
		if surface == nil || !surface.area.Contains(at) || state.active == nil {
			return false
		}
		count := 1
		if last := state.click; last != nil && last.target == surface.target && last.area == surface.area && last.point == at &&
			now.Sub(last.at) <= 500*time.Millisecond && now.Sub(last.at) >= 0 && last.count < 3 {
			count = last.count + 1
		}
		state.click = &selectionClick{target: surface.target, area: surface.area, point: at, at: now, count: count}
		rendered := a.activeRendered(*state.active)
		if rendered == nil {
			return false
		}
		row, column := int(event.Row-surface.area.Y), int(event.Column-surface.area.X)
		offset := a.scrollOffset(PaneReplies)
		line := offset + row
		if rendered.copy.isChrome(line) {
			state.click = nil
			return true
		}
		painted := surface.displayed(len(rendered.mapped.lines), offset)
		if row >= len(painted) {
			return false
		}
		text := painted[row]
		start, end, ranged := 0, 0, false
		if count > 1 {
			start, end, ranged = clickRange(text, surface.area.Width, column, count)
		}
		if ranged {
			column = start
		}
		selection := startAnchored(surface.target, *state.active, surface.area.Width, rendered, line, column, text, true)
		if ranged {
			selection.extend(rendered, line, end)
		}
		a.kept.unfocus()
		if a.kept.jump != nil {
			a.kept.cancelReading()
		}
		state.selection = selection
		if session := state.sessions[*state.active]; session != nil {
			session.setFollow(false)
		}
		a.focus = 1
		return true
	case event.Kind == tui.MouseDrag && event.Button == tui.MouseLeft:
		state.click = nil
		if state.selection == nil {
			return false
		}
		a.extendSelection(event)
		return true
	case left(event, tui.MouseUp):
		selection := state.selection
		if selection == nil || !selection.dragging {
			return false
		}
		selection.dragging = false
		if passage, ok := a.selectionPassage(selection); ok {
			a.copyJob(passage, copySelection)
		}
		return true
	}
	return false
}

// extendSelection reads the pointer against the transcript as it is now; at
// the pane's first or last row it scrolls one line toward the pointer.
func (a *boardApp) extendSelection(event tui.MouseEvent) {
	state := &a.conversation
	selection := state.selection
	rendered := a.activeRendered(selection.key)
	area := state.responseArea
	if area == nil || rendered == nil || !selection.dragging || !selection.attachedTo(rendered) {
		selection.dragging = false
		return
	}
	content := len(rendered.mapped.lines)
	rows := scrollViewport(*area, content)
	offset := a.scrollOffset(PaneReplies)
	if event.Row <= area.Y && offset > 0 {
		a.scrollPane(PaneReplies, scrollStep{lines: -1})
	} else if int(satSub16(event.Row, area.Y))+1 >= rows && offset+rows < content {
		a.scrollPane(PaneReplies, scrollStep{lines: 1})
	}
	offset = a.scrollOffset(PaneReplies)
	row := min(int(satSub16(event.Row, area.Y)), max(rows-1, 0))
	line, column := content-1, int(area.Width)
	if offset+row < content {
		line, column = offset+row, int(min(satSub16(event.Column, area.X), area.Width))
	}
	if rendered = a.activeRendered(selection.key); rendered != nil {
		selection.extend(rendered, max(line, 0), column)
	}
}
