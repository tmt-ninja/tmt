package ops

import (
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// A selection of the conversation transcript that follows its text
// (conversation/source/anchored.rs). Its ends are transcript lines and cell
// columns, not screen cells, so repainting, scrolling, new messages and a
// changing input band never move or drop it. The passage stays the literal
// displayed text, never evidence for a request or recipient.

// selectionSpot is one end; identity is its line's displayed text when set.
type selectionSpot struct {
	line, column int
	identity     string
}

func spotAt(rendered *renderedTranscript, line, column int) selectionSpot {
	return selectionSpot{line: line, column: column, identity: displayedLine(rendered, line)}
}

func (s selectionSpot) before(other selectionSpot) bool {
	return s.line < other.line || s.line == other.line && s.column <= other.column
}

// follow is the line of lines this end stands on now.
func (s selectionSpot) follow(lines []string, width uint16) (int, bool) {
	nearest := func(keep func(string) bool) (int, bool) {
		best, found := 0, false
		for index, line := range lines {
			if !keep(line) {
				continue
			}
			distance := absInt(index - s.line)
			if !found || distance < absInt(best-s.line) || distance == absInt(best-s.line) && index > best {
				best, found = index, true
			}
		}
		return best, found
	}
	old := s.identity
	if s.line < len(lines) && lines[s.line] == old {
		return s.line, true
	}
	if line, ok := nearest(func(line string) bool { return line == old }); ok {
		return line, true
	}
	if old != "" {
		if line, ok := nearest(func(line string) bool { return strings.HasPrefix(line, old) }); ok {
			return line, true
		}
	}
	// Text changed in place (an age stamp, a progress line): the same line,
	// as long as what lies before this end is what it was.
	_, kept := selectionGlyphs(old, width, 0, s.column)
	if s.line < len(lines) {
		now := lines[s.line]
		if kept.End <= len(now) && kept.End <= len(old) && now[:kept.End] == old[:kept.End] {
			return s.line, true
		}
	}
	return 0, false
}

func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

// displayedLine is the fully painted transcript line, with its gutter.
func displayedLine(rendered *renderedTranscript, line int) string {
	if rendered.copy.isChrome(line) || line < 0 || line >= len(rendered.mapped.lines) {
		return ""
	}
	return strings.TrimRight(lineText(rendered.mapped.lines[line]), " \t\n\r")
}

// selectionGlyphs is the glyph-aligned byte range of row between two columns.
func selectionGlyphs(row string, width uint16, from, to int) (tui.Editor, tui.ByteRange) {
	editor := tui.NewEditor(row)
	editor.Place(width, 0, from, false)
	editor.Place(width, 0, to, true)
	return editor, editor.Selection()
}

type anchoredSelection struct {
	// Only a stable Core key can authorize a keep. Text matching on repaint
	// is sufficient for copying, but identical bodies may be different sends.
	message string
	target  OpsTarget
	key     sessionKey
	// width is the displayed rows' cell width; wrap the transcript's.
	width         uint16
	wrap          int
	rendered      *renderedTranscript
	fixed, moving selectionSpot
	rows          map[int]string
	dragging      bool
	control       *selectionMenu
}

func startAnchored(target OpsTarget, key sessionKey, width uint16, rendered *renderedTranscript, line, column int, row string, dragging bool) *anchoredSelection {
	spot := spotAt(rendered, line, column)
	return &anchoredSelection{message: rendered.keepKeyAt(line), target: target, key: key, width: width, wrap: rendered.width, rendered: rendered, fixed: spot, moving: spot,
		rows: map[int]string{line: strings.TrimRight(row, " ")}, dragging: dragging}
}

func (s *anchoredSelection) bounds() (selectionSpot, selectionSpot) {
	if s.fixed.before(s.moving) {
		return s.fixed, s.moving
	}
	return s.moving, s.fixed
}

func (s *anchoredSelection) lines() (int, int) {
	first, last := s.bounds()
	return first.line, last.line
}

func (s *anchoredSelection) attachedTo(rendered *renderedTranscript) bool {
	return rendered.width == s.wrap
}

func (s *anchoredSelection) hasRange() bool {
	return s.fixed.line != s.moving.line || s.fixed.column != s.moving.column
}

func (s *anchoredSelection) columns(line int) (int, int) {
	first, last := s.bounds()
	from, to := 0, int(s.width)
	if line == first.line {
		from = first.column
	}
	if line == last.line {
		to = last.column
	}
	return from, to
}

// highlights is the (column, width) of every selected glyph of row.
func (s *anchoredSelection) highlights(line int, row string) [][2]int {
	from, to := s.columns(line)
	editor, selected := selectionGlyphs(row, s.width, from, to)
	if selected.Start >= selected.End {
		return nil
	}
	var cells [][2]int
	layout := editor.Layout(s.width)
	for _, cell := range (*layout.Lines)[0].Cells {
		if cell.Source.Start < selected.End && cell.Source.End > selected.Start {
			cells = append(cells, [2]int{cell.Column, cell.Width})
		}
	}
	return cells
}

type selectionPart struct {
	text   string
	range_ tui.ByteRange
}

func (s *anchoredSelection) parts() []selectionPart {
	first, last := s.lines()
	var parts []selectionPart
	for line := first; line <= last; line++ {
		row := s.rows[line]
		from, to := s.columns(line)
		_, selected := selectionGlyphs(row, s.width, from, to)
		parts = append(parts, selectionPart{row[selected.Start:selected.End], selected})
	}
	return parts
}

func (s *anchoredSelection) selected() (string, bool) {
	first, _ := s.lines()
	var texts []string
	some := false
	for offset, part := range s.parts() {
		if _, held := s.rows[first+offset]; held {
			texts = append(texts, part.text)
			some = some || part.text != ""
		}
	}
	return strings.Join(texts, "\n"), some
}

// source is the selection as its messages' source; lines without one keep
// what they display.
func (s *anchoredSelection) source(m *copyMap) (string, bool) {
	parts := s.parts()
	first, last := s.lines()
	shown := make([]string, len(parts))
	some := false
	for index, part := range parts {
		shown[index] = part.text
		some = some || part.text != ""
	}
	if !some {
		return "", false
	}
	start, end := 0, 0
	if len(parts) > 0 {
		start, end = parts[0].range_.Start, parts[len(parts)-1].range_.End
	}
	return copyPassage(m, copySelected{first: first, last: last, shown: shown,
		start: copyEnd{row: s.rows[first], at: start}, end: copyEnd{row: s.rows[last], at: end}}), true
}

func (s *anchoredSelection) capture(line int, row string) { s.rows[line] = strings.TrimRight(row, " ") }

func (s *anchoredSelection) backfill(rendered *renderedTranscript, low, high int) {
	for line := low; line < high; line++ {
		if line < len(rendered.mapped.lines) && !rendered.copy.isChrome(line) {
			if _, held := s.rows[line]; !held {
				s.rows[line] = displayedLine(rendered, line)
			}
		}
	}
}

// extend moves the free end, as a drag or a key does.
func (s *anchoredSelection) extend(rendered *renderedTranscript, line, column int) {
	if rendered.copy.isChrome(line) {
		found := false
		if line > s.fixed.line {
			for previous := line - 1; previous >= 0; previous-- {
				if !rendered.copy.isChrome(previous) {
					line, column, found = previous, int(s.width), true
					break
				}
			}
		} else {
			for next := line + 1; next < len(rendered.mapped.lines); next++ {
				if !rendered.copy.isChrome(next) {
					line, column, found = next, 0, true
					break
				}
			}
		}
		if !found {
			return
		}
	}
	low, high := min(s.moving.line, line), max(s.moving.line, line)
	s.moving = spotAt(rendered, line, column)
	s.backfill(rendered, low, high+1)
	s.control = nil
}

// resolve keeps both ends on their line through a rebuilt transcript;
// false when it was re-wrapped or an end's line is gone.
func (s *anchoredSelection) resolve(rendered *renderedTranscript) bool {
	if s.rendered == rendered {
		return true
	}
	if rendered.width != s.wrap {
		return false
	}
	lines := make([]string, len(rendered.mapped.lines))
	for line := range lines {
		lines[line] = displayedLine(rendered, line)
	}
	fixed, okFixed := s.fixed.follow(lines, s.width)
	moving, okMoving := s.moving.follow(lines, s.width)
	if !okFixed || !okMoving || rendered.copy.isChrome(fixed) || rendered.copy.isChrome(moving) {
		return false
	}
	s.rendered = rendered
	moved := fixed != s.fixed.line || moving != s.moving.line
	s.fixed.line, s.moving.line = fixed, moving
	s.fixed.identity, s.moving.identity = lines[fixed], lines[moving]
	if moved {
		s.rows = map[int]string{}
		first, last := s.lines()
		s.backfill(rendered, first, last+1)
	}
	return true
}

// key extends by a Shift+arrow over the lines the frame displays (painted
// starts at transcript line offset) and the selection itself.
func (s *anchoredSelection) keyEvent(event tui.KeyEvent, rendered *renderedTranscript, offset int, painted []string) {
	first, last := s.lines()
	low, high := min(first, offset), max(last, max(offset+len(painted)-1, 0))
	var indices []int
	var rows []string
	for line := low; line <= high; line++ {
		if rendered.copy.isChrome(line) {
			continue
		}
		indices = append(indices, line)
		switch held, ok := s.rows[line]; {
		case line >= offset && line-offset < len(painted):
			rows = append(rows, strings.TrimRight(painted[line-offset], " "))
		case ok:
			rows = append(rows, strings.TrimRight(held, " "))
		default:
			rows = append(rows, displayedLine(rendered, line))
		}
	}
	fixed, okFixed := slices.BinarySearch(indices, s.fixed.line)
	moving, okMoving := slices.BinarySearch(indices, s.moving.line)
	if !okFixed || !okMoving {
		return
	}
	editor := tui.NewEditor(strings.Join(rows, "\n"))
	editor.Place(s.width, fixed, s.fixed.column, false)
	editor.Place(s.width, moving, s.moving.column, true)
	editor.Key(event, s.width, int(^uint(0)>>1))
	cursor := editor.Layout(s.width).Cursor
	for index, line := range indices {
		s.rows[line] = rows[index]
	}
	if cursor[0] < len(indices) {
		s.moving = spotAt(rendered, indices[cursor[0]], cursor[1])
	}
	s.control = nil
}
