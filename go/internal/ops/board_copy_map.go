package ops

import (
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Copying a transcript selection as the Markdown source of its messages
// (conversation/copy.rs, #4457, #5594): each displayed line keeps the
// message and source line it came from, and a selection maps back to those
// source lines instead of the painted text. Markers, fences and table
// headers come along only with lines the selection covers whole.

type copyAt struct{ message, line int }

type copyMap struct {
	messages []string
	rows     []copyRow
}

type copyRow struct {
	at         *copyAt
	shown      string
	origins    []linkOrigin
	codeOrigin *linkOrigin
	chrome     bool
}

func (m *copyMap) isChrome(row int) bool {
	return row >= 0 && row < len(m.rows) && m.rows[row].chrome
}

func newCopyRow(at *copyAt, shown string, links []paintedLink) copyRow {
	row := copyRow{at: at, shown: shown}
	for _, link := range links {
		if link.source != nil {
			row.origins = append(row.origins, *link.source)
		}
	}
	return row
}

// copyEnd is one end of a selection: a byte in the painted text of its row.
type copyEnd struct {
	row string
	at  int
}

// copySelected is a selection of displayed lines first..last.
type copySelected struct {
	first, last int
	// shown is what each line displays inside the selection.
	shown      []string
	start, end copyEnd
}

func (s copySelected) shownAt(line int) string {
	if index := line - s.first; index >= 0 && index < len(s.shown) {
		return s.shown[index]
	}
	return ""
}

func nonspace(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, text)
}

// copyPassage is the text to copy for a selection.
func copyPassage(m *copyMap, selected copySelected) string {
	first, last := selected.first, selected.last
	var parts []string
	for line := first; line <= last; {
		if m.isChrome(line) {
			line++
			continue
		}
		var start *copyAt
		if line < len(m.rows) {
			start = m.rows[line].at
		}
		if start == nil {
			parts = append(parts, selected.shownAt(line))
			line++
			continue
		}
		// A run of displayed lines of one message copies the source lines it covers.
		low, high, end := start.line, start.line, line
		for end < last {
			index := -1
			for row := end + 1; row <= last; row++ {
				if !m.isChrome(row) {
					index = row
					break
				}
			}
			if index < 0 || index >= len(m.rows) || m.rows[index].at == nil || m.rows[index].at.message != start.message {
				break
			}
			next := m.rows[index].at
			low, high, end = min(low, next.line), max(high, next.line), index
		}
		text := m.messages[start.message]
		var head, tail *copyEdge
		if line == first {
			head = copyExact(m, text, line, selected.start, true)
		}
		if end == last {
			tail = copyExact(m, text, end, selected.end, false)
		}
		// Inside one source line, an end on its first or last character keeps
		// the line's markers only when the other end reaches the other edge.
		single := line == first && end == last && low == high
		whole := !single || head != nil && head.edge && tail != nil && tail.edge
		if single && (head == nil || tail == nil) && !copyCovers(m, selected, line, end) {
			// Text that cannot be aligned with its source copies what it displays.
			var shown []string
			for row := line; row <= end; row++ {
				shown = append(shown, strings.TrimSpace(selected.shownAt(row)))
			}
			parts = append(parts, strings.Join(shown, "\n"))
			line = end + 1
			continue
		}
		var cut copyCut
		if head != nil {
			at := head.at
			if head.edge && whole {
				at = 0
			}
			cut.head = &at
		}
		if tail != nil {
			at := tail.at
			if tail.edge && whole {
				at = int(^uint(0) >> 1)
			}
			cut.tail = &at
		}
		parts = append(parts, copySource(text, low, high, cut))
		line = end + 1
	}
	return strings.Join(parts, "\n")
}

// copyCovers: the selection holds every displayed character of lines from..to.
func copyCovers(m *copyMap, selected copySelected, from, to int) bool {
	for line := from; line <= to; line++ {
		if line < len(m.rows) && !strings.Contains(nonspace(selected.shownAt(line)), nonspace(m.rows[line].shown)) {
			return false
		}
	}
	return true
}

// copyCut is where inside its first and last source line a copy starts and
// stops; nil is the line's edge.
type copyCut struct{ head, tail *int }

type copyEdge struct {
	at   int
	edge bool
}

type copyBlock struct {
	fence      bool
	open       int
	close      *int
	head, last int
}

func copySource(text string, low, high int, cut copyCut) string {
	lines := strings.Split(text, "\n")
	high = min(high, max(len(lines)-1, 0))
	low = min(low, high)
	blocks := copyBlocks(text, lines)
	whole := func(line int) bool {
		return (line > low || cut.head == nil || *cut.head == 0) && (line < high || cut.tail == nil || *cut.tail >= len(lines[line]))
	}
	anyWhole := func(from, to int) bool {
		for line := max(from, low); line <= min(to, high); line++ {
			if whole(line) {
				return true
			}
		}
		return false
	}
	var out []string
	for _, block := range blocks {
		if block.fence {
			end := len(lines)
			if block.close != nil {
				end = *block.close
			}
			if block.open < low && low < end && anyWhole(block.open+1, max(end-1, 0)) {
				out = append(out, lines[block.open])
			}
		} else if block.head+1 < low && low <= block.last && anyWhole(block.head+2, block.last) {
			out = append(out, lines[block.head], lines[block.head+1])
		}
	}
	for line := low; line <= high; line++ {
		text := lines[line]
		fenced := slices.ContainsFunc(blocks, func(block copyBlock) bool {
			return block.fence && block.open < line && (block.close == nil || line < *block.close)
		})
		hardBreak := !fenced && line+1 < len(lines) && strings.HasSuffix(text, "  ")
		start := 0
		if line == low && cut.head != nil && charBoundary(text, *cut.head) {
			start = *cut.head
		}
		to := -1
		if line == high && cut.tail != nil {
			if at := min(*cut.tail, len(text)); charBoundary(text, at) {
				to = at
			}
		}
		if to >= 0 {
			if fenced {
				to = max(to, start)
			} else {
				to = copyClosing(text, start, max(to, start))
			}
			text = text[:min(to, len(text))]
		}
		text = text[min(start, len(text)):]
		if to >= 0 && hardBreak {
			text = strings.TrimRight(text, " ")
		}
		out = append(out, text)
	}
	for _, block := range blocks {
		if block.fence && block.close != nil && block.open < high && high < *block.close && anyWhole(block.open+1, *block.close-1) {
			out = append(out, lines[*block.close])
		}
	}
	return strings.Join(out, "\n")
}

func charBoundary(text string, at int) bool {
	return at == len(text) || at >= 0 && at < len(text) && utf8.RuneStart(text[at])
}

// copyExact is where in the source line behind displayed row the end falls:
// the source byte of the character there, and whether it is the line's
// first (head) or last (tail) displayed character. Painted-only glyphs are
// skipped; nil when the text cannot be aligned with its source.
func copyExact(m *copyMap, text string, row int, end copyEnd, head bool) *copyEdge {
	if row < 0 || row >= len(m.rows) || m.rows[row].at == nil {
		return nil
	}
	mapped := m.rows[row]
	sourceLine := *mapped.at
	lines := strings.Split(text, "\n")
	if sourceLine.line >= len(lines) {
		return nil
	}
	line := lines[sourceLine.line]
	lineStart := 0
	for _, previous := range lines[:sourceLine.line] {
		lineStart += len(previous) + 1
	}
	sameAt := func(index int) bool {
		return index >= 0 && index < len(m.rows) && m.rows[index].at != nil && *m.rows[index].at == sourceLine
	}
	if code := mapped.codeOrigin; code != nil {
		if code.shown[1] > len(mapped.shown) {
			return nil
		}
		caption := strings.TrimRight(mapped.shown[:code.shown[1]], " ")
		lead := strings.Index(end.row, caption)
		if lead < 0 {
			return nil
		}
		cell := min(max(end.at-lead, 0), len(caption))
		offset := max(cell-code.shown[0], 0)
		if code.source[1] > len(text) || code.shown[1] > len(mapped.shown) {
			return nil
		}
		original := text[code.source[0]:code.source[1]]
		at := offset
		switch {
		case !head && cell == len(caption):
			at = len(original)
		case original == mapped.shown[code.shown[0]:code.shown[1]]:
		case offset == 0:
			at = 0
		default:
			at = len(original)
		}
		neighbor := row + 1
		if head {
			neighbor = row - 1
		}
		edge := !sameAt(neighbor) && (head && offset == 0 || !head && cell == len(caption))
		if code.source[0] < lineStart {
			return nil
		}
		return &copyEdge{at: code.source[0] - lineStart + at, edge: edge}
	}
	// Spaces are not anchors, and the painted row may carry a border beside
	// the displayed text: find that text inside it.
	painted := nonspace(end.row)
	byte := strings.Index(painted, nonspace(mapped.shown))
	if byte < 0 {
		return nil
	}
	lead := utf8.RuneCountInString(painted[:byte])
	ordinal := max(utf8.RuneCountInString(nonspace(end.row[:min(end.at, len(end.row))]))-lead, 0)
	top, bottom := row, row
	for top > 0 && sameAt(top-1) {
		top--
	}
	for sameAt(bottom + 1) {
		bottom++
	}
	type sourceChar struct {
		at int
		r  rune
	}
	var sourceChars []sourceChar
	for at, r := range line {
		if !unicode.IsSpace(r) {
			sourceChars = append(sourceChars, sourceChar{at, r})
		}
	}
	next := 0
	type shownChar struct{ row, nth, from, to int }
	var shown []shownChar
	for index := top; index <= bottom; index++ {
		displayed := m.rows[index]
		origins := displayed.origins
		nth := 0
		for at, r := range displayed.shown {
			if unicode.IsSpace(r) {
				continue
			}
			for len(origins) > 0 && origins[0].shown[1] <= at {
				origins = origins[1:]
			}
			if len(origins) > 0 && origins[0].shown[0] <= at && at < origins[0].shown[1] {
				from, to := origins[0].source[0]-lineStart, origins[0].source[1]-lineStart
				if from < 0 || to < 0 || to > len(line) {
					return nil
				}
				for next < len(sourceChars) && sourceChars[next].at < to {
					next++
				}
				shown = append(shown, shownChar{index, nth, from, to})
			} else {
				for find := next; find < len(sourceChars); find++ {
					if sourceChars[find].r == r {
						next = find + 1
						shown = append(shown, shownChar{index, nth, sourceChars[find].at, sourceChars[find].at + utf8.RuneLen(r)})
						break
					}
				}
			}
			nth++
		}
	}
	if len(shown) == 0 {
		return nil
	}
	first, last := shown[0], shown[len(shown)-1]
	before := func(c shownChar) bool { return c.row < row || c.row == row && c.nth < ordinal }
	if head {
		for _, c := range shown {
			if !before(c) {
				return &copyEdge{at: c.from, edge: c == first}
			}
		}
		return nil
	}
	for index := len(shown) - 1; index >= 0; index-- {
		if c := shown[index]; before(c) {
			return &copyEdge{at: c.to, edge: c == last}
		}
	}
	return nil
}

// copyClosing moves end past the closing marker of an emphasis, code span or
// strike that opens inside the copied text and closes right after it.
func copyClosing(line string, start, end int) int {
	if end >= len(line) || !utf8.RuneStart(line[end]) {
		return end
	}
	run := ""
	for _, r := range line[end:] {
		if r != '*' && r != '_' && r != '~' && r != '`' {
			break
		}
		run += string(r)
	}
	if run == "" {
		return end
	}
	if strings.Count(line[start:end], run)%2 == 1 {
		return end + len(run)
	}
	return end
}

func copyBlocks(text string, lines []string) []copyBlock {
	starts := []int{0}
	for at := range len(text) {
		if text[at] == '\n' {
			starts = append(starts, at+1)
		}
	}
	lineOf := func(at int) int {
		return max(sort.Search(len(starts), func(index int) bool { return starts[index] > at })-1, 0)
	}
	var blocks []copyBlock
	for _, event := range markdownEvents(text) {
		if event.kind != mdStart {
			continue
		}
		last := lineOf(max(event.end-1, event.start))
		switch {
		case event.tag == mdCodeBlock && event.fenced:
			open := lineOf(event.start)
			block := copyBlock{fence: true, open: open}
			if last > open && last < len(lines) {
				trimmed := strings.TrimLeftFunc(lines[last], unicode.IsSpace)
				if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
					close := last
					block.close = &close
				}
			}
			blocks = append(blocks, block)
		case event.tag == mdTable:
			blocks = append(blocks, copyBlock{head: lineOf(event.start), last: last})
		}
	}
	return blocks
}
