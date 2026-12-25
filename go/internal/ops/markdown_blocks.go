package ops

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Structured blocks keep their source-line identities (markdown/blocks.rs,
// markdown/tables.rs).

const codeContinuation = "↪"

func (r *mdRenderer) codeBlock(e mdEvent) {
	r.skipUntil = e.end
	if r.preserveBreaks && e.fenced {
		language := ""
		if fields := strings.Fields(singleLine(e.info)); len(fields) > 0 {
			language = fields[0]
		}
		var command *string
		if r.nextCommand < len(r.commands) {
			if reference := r.commands[r.nextCommand]; !reference.console && reference.start == e.start {
				switch strings.ToLower(language) {
				case "sh", "bash", "shell", "zsh":
					if script, ok := ptyprotocol.Script(reference.command.text); ok {
						command = &script
					}
				default:
					if ptyprotocol.ValidCommand(reference.command.text) {
						text := reference.command.text
						command = &text
					}
				}
			}
		}
		r.fences = append(r.fences, struct {
			block int
			fence mdFence
		}{len(r.blocks), mdFence{language: language, start: e.start, end: e.end, command: command}})
	}
	style := r.look.role(clistyle.RoleCode).Patch(r.look.role(clistyle.RoleTrack))
	if r.nextCommand < len(r.commands) {
		if reference := r.commands[r.nextCommand]; !reference.console && reference.start == e.start {
			// The fence is one action, with an exact addressed fragment on each row.
			occurrence := r.nextMention
			r.nextMention++
			r.nextCommand++
			first := r.lineOf(reference.contentStart)
			start := reference.contentStart
			for offset, line := range strings.Split(reference.command.shown, "\n") {
				at := start
				r.codeLine(line, first+offset, &at, style, &codeLink{command: reference.command, occurrence: occurrence, first: offset == 0})
				start += len(line) + 1
			}
			return
		}
	}
	raw := r.source[e.start:e.end]
	painted := false
	for _, inner := range plainMarkdownEvents(raw) {
		body, at := "", 0
		switch {
		case inner.kind == mdStart && inner.tag == mdCodeBlock && len(inner.lines) > 0:
			var lines []string
			for _, line := range inner.lines {
				lines = append(lines, line.text)
			}
			body, at = strings.Join(lines, "\n")+"\n", inner.lines[0].start
		case inner.kind == mdText:
			body, at = inner.text, inner.start
		default:
			continue
		}
		first := r.lineOf(e.start + at)
		for offset, line := range strings.Split(strings.TrimSuffix(body, "\n"), "\n") {
			index := first + offset
			lineStart := r.starts[min(index, len(r.starts)-1)]
			lineEnd := len(r.source)
			if index+1 < len(r.starts) {
				lineEnd = r.starts[index+1]
			}
			original := strings.TrimRight(r.source[lineStart:lineEnd], "\r\n")
			// The parser may omit fence indentation from the painted line.
			var start *int
			if prefix, ok := strings.CutSuffix(original, line); ok {
				at := lineStart + len(prefix)
				start = &at
			}
			var link *codeLink
			if r.nextCommand < len(r.commands) {
				if reference := r.commands[r.nextCommand]; reference.console && reference.contentStart == lineStart && reference.contentEnd <= e.end {
					link = &codeLink{command: reference.command, occurrence: r.nextMention, first: true}
					r.nextMention++
					r.nextCommand++
				}
			}
			r.codeLine(line, index, start, style, link)
			painted = true
		}
	}
	if !painted {
		r.codeLine("", r.sourceLine, nil, style, nil)
	}
}

type codeLink struct {
	command    shownCommand
	occurrence int
	first      bool
}

func (r *mdRenderer) codeLine(line string, sourceLine int, start *int, style tui.Style, link *codeLink) {
	// Keep non-conversation uses inert; drop exact offsets if that changes bytes.
	if strings.IndexFunc(line, unicode.IsControl) >= 0 {
		line, start = sanitize(line), nil
	}
	if link != nil && link.first {
		if shown, _, _ := strings.Cut(link.command.shown, "\n"); shown == line {
			text, _, _ := strings.Cut(link.command.text, "\n")
			if prefix, ok := strings.CutSuffix(line, text); ok {
				line = text
				if start != nil {
					at := *start + len(prefix)
					start = &at
				}
			}
		}
	}
	used := 0
	for {
		rest := line[used:]
		first := 0
		if rest != "" {
			_, _, first, _ = clistyle.NextDisplayGrapheme(rest, -1)
		}
		marker := used > 0 && first < r.width
		chip := link != nil && strings.TrimSpace(rest) != ""
		chipPrefix := ""
		if link != nil && link.first && chip && used == 0 {
			switch {
			case r.width == 1:
			case r.width <= 3:
				chipPrefix = "▶"
			default:
				chipPrefix = " ▶ "
			}
		}
		markerCells := 0
		if marker {
			markerCells = 1
		}
		chipSuffix := 0
		if chip && r.width > clistyle.DisplayWidth(chipPrefix)+markerCells+1 {
			chipSuffix = 1
		}
		room := r.width - markerCells - clistyle.DisplayWidth(chipPrefix) - chipSuffix
		width, size := 0, 0
		fallback := first > room
		if fallback {
			cluster, _, _, _ := clistyle.NextDisplayGrapheme(rest, -1)
			size, width = len(cluster), 1
		} else {
			for remaining, state := rest, -1; remaining != ""; {
				cluster, next, cells, nextState := clistyle.NextDisplayGrapheme(remaining, state)
				if width+cells > room {
					break
				}
				width += cells
				size += len(cluster)
				remaining, state = next, nextState
			}
		}
		fragment := rest[:size]
		if fallback {
			fragment = "�"
		}
		var parts []mdPart
		shownStart := 0
		if marker {
			parts = append(parts, newPart(codeContinuation, style.Patch(r.look.role(clistyle.RoleDim)), sourceLine, nil, 0))
			shownStart = len(codeContinuation)
		}
		fragmentStart := shownStart + len(chipPrefix)
		var origin *linkOrigin
		if start != nil {
			origin = &linkOrigin{source: [2]int{*start + used, *start + used + size}, shown: [2]int{fragmentStart, fragmentStart + len(fragment)}}
		}
		part := newPart(fragment, style, sourceLine, nil, 0)
		if link != nil && chip {
			command := link.command
			part.text = chipPrefix + fragment + strings.Repeat(" ", chipSuffix)
			part.member, part.occurrence = &linkTarget{kind: linkCommand, command: &command}, link.occurrence
			part.style = r.look.selection()
			if origin != nil {
				source := origin.source
				part.sourceRange = &source
			}
		}
		parts = append(parts, part)
		if width < room {
			parts = append(parts, newPart(strings.Repeat(" ", room-width), style, sourceLine, nil, 0))
		}
		r.blocks = append(r.blocks, mdBlock{parts: parts, sourceLine: sourceLine, literal: true, codeOrigin: origin, style: style})
		used += size
		if used >= len(line) {
			break
		}
	}
}

// fenceBodies are each fenced block's range and exact source body: the
// parser's code offsets, never its normalized text (blocks.rs source_bodies).
func fenceBodies(source string) []struct {
	start, end int
	body       string
} {
	var bodies []struct {
		start, end int
		body       string
	}
	containers := 0
	for _, e := range markdownEvents(source) {
		switch {
		case e.kind == mdStart && (e.tag == mdBlockQuote || e.tag == mdItem):
			containers++
		case e.kind == mdEnd && (e.tag == mdBlockQuote || e.tag == mdItem):
			containers--
		case e.kind == mdStart && e.tag == mdCodeBlock && e.fenced:
			var body strings.Builder
			if containers > 0 {
				for _, line := range e.lines {
					body.WriteString(source[line.start:line.end])
				}
			} else if open := strings.IndexByte(source[e.start:e.end], '\n'); open >= 0 && len(e.lines) > 0 {
				body.WriteString(source[e.start+open+1 : e.lines[len(e.lines)-1].end])
			}
			bodies = append(bodies, struct {
				start, end int
				body       string
			}{e.start, e.end, body.String()})
		}
	}
	return bodies
}

// recoverFenceBodies gives each painted fence its original body, when the
// sanitized projection kept the same fences.
func recoverFenceBodies(fences []mdRowFence, source, clean string) {
	originals := fenceBodies(source)
	display := make([][2]int, len(originals))
	for index, original := range originals {
		display[index] = [2]int{original.start, original.end}
	}
	if source != clean {
		projected := fenceBodies(clean)
		if len(projected) != len(originals) {
			return
		}
		for index := range originals {
			if sanitize(originals[index].body) != sanitize(projected[index].body) {
				return
			}
			display[index] = [2]int{projected[index].start, projected[index].end}
		}
	}
	next := 0
	for index := range fences {
		fence := &fences[index].fence
		for next < len(display) && display[next][0] < fence.start {
			next++
		}
		if next < len(display) && display[next] == [2]int{fence.start, fence.end} {
			body := originals[next].body
			fence.body = &body
			next++
		}
	}
}

// columnFloor is the least a column keeps when a wide table is squeezed.
const columnFloor = 2

type mdTableRowBuild struct {
	source int
	head   bool
	cells  [][]mdPart
}

type mdTableBuild struct {
	start, end int
	heading    bool
	head       bool
	rowSource  int
	row        [][]mdPart
	rows       []mdTableRowBuild
}

func (r *mdRenderer) tableStart(start, end int) {
	r.table = &mdTableBuild{start: start, end: end, heading: r.heading, rowSource: r.sourceLine}
}

// tableEvent reads the table structure; inline events in a cell go through
// the ordinary handlers.
func (r *mdRenderer) tableEvent(e mdEvent) bool {
	line := r.lineOf(e.start)
	table := r.table
	if table == nil {
		return false
	}
	switch {
	case e.kind == mdStart && e.tag == mdTableHead:
		table.head, table.rowSource = true, line
	case e.kind == mdStart && e.tag == mdTableRow:
		table.rowSource = line
	case e.kind == mdStart && e.tag == mdTableCell:
		r.heading = table.heading || table.head
		r.sourceLine = table.rowSource
		r.start("", 0)
	case e.kind == mdEnd && e.tag == mdTableCell:
		var cell []mdPart
		if r.current != nil {
			cell = r.current.parts
			r.current = nil
		}
		table.row = append(table.row, cell)
	case e.kind == mdEnd && (e.tag == mdTableHead || e.tag == mdTableRow):
		table.rows = append(table.rows, mdTableRowBuild{source: table.rowSource, head: table.head, cells: table.row})
		table.row, table.head = nil, false
	case e.kind == mdEnd && e.tag == mdTable:
		r.table = nil
		r.heading = table.heading
		r.current = nil
		r.layOut(table)
	case e.kind == mdSoftBreak || e.kind == mdHardBreak:
		// A cell is one line of prose; its breaks read as spaces.
		r.push(" ", r.style())
	default:
		return false
	}
	return true
}

func partsWidth(parts []mdPart) int {
	width := 0
	for _, part := range parts {
		width += part.width()
	}
	return width
}

func (r *mdRenderer) layOut(table *mdTableBuild) {
	columns := 0
	for _, row := range table.rows {
		columns = max(columns, len(row.cells))
	}
	natural := make([]int, columns)
	floors := make([]int, columns)
	for column := range columns {
		for _, row := range table.rows {
			if column < len(row.cells) {
				natural[column] = max(natural[column], partsWidth(row.cells[column]))
			}
		}
		floors[column] = min(natural[column], columnFloor)
	}
	quote, indent := r.quoteDepth*2, len(r.lists)*2
	overhead := columns*3 + 1
	available := max(r.width-(quote+indent), 0)
	sum := func(values []int) int {
		total := 0
		for _, value := range values {
			total += value
		}
		return total
	}
	if columns == 0 || sum(floors)+overhead > available {
		r.sourceLine = r.lineOf(table.start)
		r.showSource(table.start, table.end)
		return
	}
	widths := slices.Clone(natural)
	for sum(widths)+overhead > available {
		widest := -1
		for column := range columns {
			if widths[column] > floors[column] && (widest < 0 || widths[column] > widths[widest]) {
				widest = column
			}
		}
		widths[widest]--
	}
	rule, text := r.look.role(clistyle.RoleDim), r.look.role(clistyle.RoleText)
	border := func(left, join, right string) string {
		var out strings.Builder
		out.WriteString(left)
		for index, width := range widths {
			if index > 0 {
				out.WriteString(join)
			}
			out.WriteString(strings.Repeat("─", width+2))
		}
		out.WriteString(right)
		return out.String()
	}
	lead := func(source int) []mdPart {
		var parts []mdPart
		if r.quoteDepth > 0 {
			parts = append(parts, newPart(strings.Repeat("▎ ", r.quoteDepth), rule, source, nil, 0))
		}
		if indent > 0 {
			parts = append(parts, newPart(strings.Repeat(" ", indent), text, source, nil, 0))
		}
		return parts
	}
	first, last := table.rows[0].source, table.rows[len(table.rows)-1].source
	r.tableLine(append(lead(first), newPart(border("┌", "┬", "┐"), rule, first, nil, 0)), first)
	for rowIndex, row := range table.rows {
		wrapped := make([][][]mdPart, columns)
		for column := range columns {
			if column < len(row.cells) {
				wrapped[column] = wrapParts(row.cells[column], widths[column])
			} else {
				wrapped[column] = [][]mdPart{nil}
			}
		}
		height := 1
		for _, cell := range wrapped {
			height = max(height, len(cell))
		}
		for visual := range height {
			parts := append(lead(row.source), newPart("│", rule, row.source, nil, 0))
			for column, width := range widths {
				var content []mdPart
				if visual < len(wrapped[column]) {
					content = wrapped[column][visual]
				}
				parts = append(parts, newPart(" ", text, row.source, nil, 0))
				parts = append(parts, content...)
				parts = append(parts, newPart(strings.Repeat(" ", max(width-partsWidth(content), 0)+1), text, row.source, nil, 0),
					newPart("│", rule, row.source, nil, 0))
			}
			if r.preserveBreaks && (row.head || rowIndex%2 == 0) {
				amount := 4
				if row.head {
					amount = 13
				}
				fill := r.look.wash(clistyle.RoleAccent, amount)
				for i := range parts {
					parts[i].style = parts[i].style.Patch(fill)
				}
			}
			r.tableLine(parts, row.source)
		}
		if row.head {
			r.tableLine(append(lead(row.source), newPart(border("├", "┼", "┤"), rule, row.source, nil, 0)), row.source)
		}
	}
	r.tableLine(append(lead(last), newPart(border("└", "┴", "┘"), rule, last, nil, 0)), last)
}

func (r *mdRenderer) tableLine(parts []mdPart, sourceLine int) {
	r.blocks = append(r.blocks, mdBlock{parts: parts, sourceLine: sourceLine, literal: true})
}

// wrapParts wraps one cell into rows of at most width cells; a longer word
// splits between characters, each piece keeping its style and link.
func wrapParts(parts []mdPart, width int) [][]mdPart {
	width = max(width, 1)
	type piece struct {
		part int
		text string
	}
	lines := [][]piece{nil}
	used := 0
	add := func(part int, text string) {
		line := &lines[len(lines)-1]
		if last := len(*line) - 1; last >= 0 && (*line)[last].part == part {
			(*line)[last].text += text
			return
		}
		*line = append(*line, piece{part, text})
	}
	words := wrapWords(parts)
	for at, word := range words {
		index, part := word.part, word.mdPart
		if part.atomic() {
			caption := fitCaption(part.text, width)
			used = 0
			for _, shown := range lines[len(lines)-1] {
				used += clistyle.DisplayWidth(shown.text)
			}
			captionWidth := clistyle.DisplayWidth(caption)
			if used > 0 && used+captionWidth+marksAfter(words, at, "") > width {
				lines = append(lines, nil)
				used = 0
			}
			add(index, caption)
			used += captionWidth
			continue
		}
		body := strings.TrimRight(part.text, " ")
		if used > 0 && !word.marks && used+charCells(body)+marksAfter(words, at, "") > width {
			lines = append(lines, nil)
			used = 0
		}
		for offset, character := range body {
			after := 0
			if closingMarks(string(character)) == 0 {
				_, size := utf8.DecodeRuneInString(body[offset:])
				after = marksAfter(words, at, body[offset+size:])
			}
			if charWidth(character) > width {
				character = '…'
			}
			size := charWidth(character)
			if size+after > width {
				after = 0 // no row has room for all of them
			}
			if used > 0 && used+size+after > width {
				lines = append(lines, nil)
				used = 0
			}
			add(index, string(character))
			used += size
		}
		if strings.HasSuffix(part.text, " ") && used > 0 && used < width {
			add(index, " ")
			used++
		}
	}
	out := make([][]mdPart, len(lines))
	for row, line := range lines {
		for _, shown := range line {
			part := parts[shown.part]
			copied := newPart(shown.text, part.style, part.source, part.member, part.occurrence)
			copied.sourceRange = part.sourceRange
			out[row] = append(out[row], copied)
		}
	}
	return out
}
