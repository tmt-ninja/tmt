package ops

import (
	"bytes"
	"slices"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	east "github.com/yuin/goldmark/extension/ast"
	gparser "github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// The message Markdown event walk (markdown.rs runs pulldown-cmark 0.13.4
// with tables and footnotes and reads its offset events). This adapter parses
// with goldmark and yields the same events with the same source ranges where
// the renderer reads them: every event's start line, a text's exact bytes,
// and the whole source of a block shown as written. Footnote definitions stay
// where they were written, as pulldown-cmark leaves them.

type mdKind int

const (
	mdStart mdKind = iota
	mdEnd
	mdText
	mdCode
	mdInlineHTML
	mdFootnoteRef
	mdSoftBreak
	mdHardBreak
	mdRule
)

type mdTag int

const (
	mdParagraph mdTag = iota
	mdHeading
	mdBlockQuote
	mdCodeBlock
	mdHTMLBlock
	mdList
	mdItem
	mdFootnoteDefinition
	mdTable
	mdTableHead
	mdTableRow
	mdTableCell
	mdEmphasis
	mdStrong
	mdLink
	mdImage
)

// mdEvent is one pulldown-cmark event and its source range.
type mdEvent struct {
	kind       mdKind
	tag        mdTag
	text       string // Text, Code, InlineHtml, FootnoteRef; a link's destination
	start, end int
	// listStart is an ordered list's first number.
	listStart *uint64
	// fenced code: its info string; lines are a code block's body lines.
	fenced bool
	info   string
	lines  []mdLine
	// columns is a table's column count.
	columns int
}

// mdLine is one code body line and where it starts in the source.
type mdLine struct {
	text  string
	start int
}

var markdownParser = gparser.NewParser(
	gparser.WithBlockParsers(append(gparser.DefaultBlockParsers(),
		util.Prioritized(extension.NewFootnoteBlockParser(), 999))...),
	gparser.WithInlineParsers(append(gparser.DefaultInlineParsers(),
		util.Prioritized(extension.NewFootnoteParser(), 101))...),
	gparser.WithParagraphTransformers(append(gparser.DefaultParagraphTransformers(),
		util.Prioritized(extension.NewTableParagraphTransformer(), 200))...),
	gparser.WithASTTransformers(util.Prioritized(extension.NewTableASTTransformer(), 0)),
)

type mdWalk struct {
	source []byte
	starts []int
	events []mdEvent
	// cursor is where the last block ended, for nodes with no source bytes.
	cursor int
	// defs are footnote labels by their index, for references.
	defs map[int][]byte
}

// markdownEvents parses source as pulldown-cmark reads a message.
func markdownEvents(source string) []mdEvent {
	w := &mdWalk{source: []byte(source), starts: []int{0}, defs: map[int][]byte{}}
	for index, b := range w.source {
		if b == '\n' {
			w.starts = append(w.starts, index+1)
		}
	}
	document := markdownParser.Parse(text.NewReader(w.source))
	_ = ast.Walk(document, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if def, ok := n.(*east.Footnote); ok && entering {
			w.defs[def.Index] = def.Ref
		}
		return ast.WalkContinue, nil
	})
	w.blocks(document)
	// Texts between other events read as one, where either parser may split.
	var joined []mdEvent
	for _, event := range w.events {
		if last := len(joined) - 1; event.kind == mdText && last >= 0 && joined[last].kind == mdText {
			joined[last].text += event.text
			joined[last].end = event.end
			continue
		}
		joined = append(joined, event)
	}
	return joined
}

func (w *mdWalk) lineStart(at int) int {
	line, _ := slices.BinarySearch(w.starts, at+1)
	return w.starts[max(line-1, 0)]
}

// lineEnd is the byte after at's line, its newline included.
func (w *mdWalk) lineEnd(at int) int {
	if index := bytes.IndexByte(w.source[min(at, len(w.source)):], '\n'); index >= 0 {
		return at + index + 1
	}
	return len(w.source)
}

// firstByte is the first non-space byte of at's line, before at.
func (w *mdWalk) firstByte(at int) int {
	for start := w.lineStart(at); start < at; start++ {
		if b := w.source[start]; b != ' ' && b != '\t' {
			return start
		}
	}
	return at
}

// extent is the first and last source byte a node's segments cover.
func (w *mdWalk) extent(node ast.Node) (int, int, bool) {
	first, last, found := 0, 0, false
	take := func(segment text.Segment) {
		if segment.Stop < segment.Start || segment.Start < 0 {
			return
		}
		if !found || segment.Start < first {
			first = segment.Start
		}
		if !found || segment.Stop > last {
			last = segment.Stop
		}
		found = true
	}
	_ = ast.Walk(node, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.Text:
			take(n.Segment)
		case *ast.RawHTML:
			for index := 0; index < n.Segments.Len(); index++ {
				take(n.Segments.At(index))
			}
		case *ast.AutoLink:
			take(text.NewSegment(w.autoLinkStart(n), w.autoLinkStart(n)+1))
		case *ast.FencedCodeBlock:
			if n.Info != nil {
				take(n.Info.Segment)
			}
		case *ast.HTMLBlock:
			if n.HasClosure() {
				take(n.ClosureLine)
			}
		}
		if n.Type() == ast.TypeBlock {
			for index := 0; index < n.Lines().Len(); index++ {
				take(n.Lines().At(index))
			}
		}
		return ast.WalkContinue, nil
	})
	return first, last, found
}

func (w *mdWalk) autoLinkStart(n *ast.AutoLink) int {
	// The value's segment is the label; Text is deprecated but the segment is
	// the only source position goldmark keeps.
	label := n.Label(w.source)
	at := w.cursor
	if index := bytes.Index(w.source[at:], append([]byte{'<'}, label...)); index >= 0 {
		return at + index
	}
	return at
}

func (w *mdWalk) add(event mdEvent) {
	w.events = append(w.events, event)
}

// children is a node's block children in source order, each footnote list
// opened into its definitions.
func (w *mdWalk) children(parent ast.Node) []ast.Node {
	var nodes []ast.Node
	for child := parent.FirstChild(); child != nil; child = child.NextSibling() {
		if list, ok := child.(*east.FootnoteList); ok {
			for def := list.FirstChild(); def != nil; def = def.NextSibling() {
				nodes = append(nodes, def)
			}
			continue
		}
		nodes = append(nodes, child)
	}
	position := map[ast.Node]int{}
	for _, node := range nodes {
		position[node] = w.blockStart(node)
	}
	slices.SortStableFunc(nodes, func(a, b ast.Node) int { return position[a] - position[b] })
	return nodes
}

// blockStart is where pulldown-cmark starts a block's range.
func (w *mdWalk) blockStart(node ast.Node) int {
	if def, ok := node.(*east.Footnote); ok {
		return w.footnoteStart(def)
	}
	if fenced, ok := node.(*ast.FencedCodeBlock); ok && fenced.Info == nil {
		// The opening fence is the line above the body, or the next fence.
		at := w.cursor
		if fenced.Lines().Len() > 0 {
			at = w.lineStart(fenced.Lines().At(0).Start) - 1
			return w.firstByte(w.lineEnd(w.lineStart(max(at, 0))) - 1)
		}
		for ; at < len(w.source); at = w.lineEnd(at) {
			if line := bytes.TrimLeft(w.source[at:w.lineEnd(at)], " "); bytes.HasPrefix(line, []byte("```")) || bytes.HasPrefix(line, []byte("~~~")) {
				return w.firstByte(w.lineEnd(at) - 1)
			}
		}
		return w.cursor
	}
	first, _, found := w.extent(node)
	if !found {
		return w.cursor
	}
	switch node.(type) {
	case *ast.Paragraph, *ast.CodeBlock, *ast.HTMLBlock, *ast.TextBlock:
		return first
	}
	return w.firstByte(first)
}

func (w *mdWalk) footnoteStart(def *east.Footnote) int {
	marker := append(append([]byte("[^"), def.Ref...), ']', ':')
	from := w.cursor
	if first, _, found := w.extent(def); found {
		from = w.lineStart(first)
	}
	if index := bytes.Index(w.source[from:], marker); index >= 0 {
		return from + index
	}
	return from
}

func (w *mdWalk) blocks(parent ast.Node) {
	for _, node := range w.children(parent) {
		w.block(node)
	}
}

func (w *mdWalk) block(node ast.Node) {
	start := w.blockStart(node)
	first, last, found := w.extent(node)
	end := start
	if found {
		end = w.lineEnd(max(last-1, first))
	}
	open := func(tag mdTag) mdEvent { return mdEvent{kind: mdStart, tag: tag, start: start, end: end} }
	closing := func(tag mdTag) { w.add(mdEvent{kind: mdEnd, tag: tag, start: start, end: end}) }
	switch n := node.(type) {
	case *ast.Paragraph:
		w.add(open(mdParagraph))
		w.inlines(n)
		closing(mdParagraph)
	case *ast.TextBlock:
		// A tight list item's text has no paragraph of its own.
		w.inlines(n)
	case *ast.Heading:
		if n.Lines().Len() > 0 && !w.atxHeading(start) {
			// A setext heading ends after its underline.
			end = w.lineEnd(end)
		}
		event := open(mdHeading)
		event.end = end
		w.add(event)
		w.inlines(n)
		closing(mdHeading)
	case *ast.ThematicBreak:
		at := w.cursor
		if found {
			at = first
		} else {
			at = w.thematicBreakAt(at)
		}
		w.add(mdEvent{kind: mdRule, start: at, end: w.lineEnd(at)})
		end = w.lineEnd(at)
	case *ast.Blockquote:
		w.add(open(mdBlockQuote))
		w.blocks(n)
		closing(mdBlockQuote)
	case *ast.List:
		event := open(mdList)
		if n.IsOrdered() {
			number := uint64(n.Start)
			event.listStart = &number
		}
		w.add(event)
		w.blocks(n)
		closing(mdList)
	case *ast.ListItem:
		w.add(open(mdItem))
		w.blocks(n)
		closing(mdItem)
	case *ast.FencedCodeBlock:
		end = w.fencedEnd(n, start)
		event := mdEvent{kind: mdStart, tag: mdCodeBlock, start: start, end: end, fenced: true, lines: w.codeLines(n)}
		if n.Info != nil {
			event.info = string(n.Info.Segment.Value(w.source))
		}
		w.add(event)
		closing(mdCodeBlock)
	case *ast.CodeBlock:
		w.add(mdEvent{kind: mdStart, tag: mdCodeBlock, start: start, end: end, lines: w.codeLines(n)})
		closing(mdCodeBlock)
	case *ast.HTMLBlock:
		if n.HasClosure() {
			end = w.lineEnd(n.ClosureLine.Start)
		}
		w.add(mdEvent{kind: mdStart, tag: mdHTMLBlock, start: start, end: end})
		closing(mdHTMLBlock)
	case *east.Footnote:
		if !found {
			end = w.lineEnd(start)
		}
		w.add(mdEvent{kind: mdStart, tag: mdFootnoteDefinition, start: start, end: end, text: string(n.Ref)})
		closing(mdFootnoteDefinition)
	case *east.Table:
		// The delimiter row belongs to the table even when no body row follows.
		end = max(end, w.lineEnd(w.lineEnd(start)))
		event := open(mdTable)
		event.end, event.columns = end, len(n.Alignments)
		w.add(event)
		for row := n.FirstChild(); row != nil; row = row.NextSibling() {
			w.tableRow(row)
		}
		closing(mdTable)
	}
	w.cursor = max(w.cursor, end)
}

func (w *mdWalk) atxHeading(start int) bool {
	return start < len(w.source) && w.source[start] == '#'
}

func (w *mdWalk) thematicBreakAt(from int) int {
	for at := from; at < len(w.source); at = w.lineEnd(at) {
		line := strings.TrimSpace(string(w.source[at:w.lineEnd(at)]))
		if line != "" {
			return w.firstByte(at + len(string(w.source[at:w.lineEnd(at)])) - 1)
		}
	}
	return from
}

// fencedEnd ends a fenced block after its closing fence, when it has one.
func (w *mdWalk) fencedEnd(n *ast.FencedCodeBlock, start int) int {
	fence := w.source[start]
	open := 0
	for start+open < len(w.source) && w.source[start+open] == fence {
		open++
	}
	at := w.lineEnd(start)
	if lines := n.Lines(); lines.Len() > 0 {
		at = w.lineEnd(lines.At(lines.Len() - 1).Start)
	}
	if at >= len(w.source) {
		return len(w.source)
	}
	line := w.source[at:w.lineEnd(at)]
	trimmed := bytes.TrimLeft(line, " ")
	count := 0
	for count < len(trimmed) && trimmed[count] == fence {
		count++
	}
	if len(line)-len(trimmed) <= 3 && count >= open && len(bytes.TrimSpace(trimmed[count:])) == 0 {
		return w.lineEnd(at)
	}
	return at
}

func (w *mdWalk) codeLines(n ast.Node) []mdLine {
	var out []mdLine
	for index := 0; index < n.Lines().Len(); index++ {
		segment := n.Lines().At(index)
		value := string(segment.Value(w.source))
		// A tab's padding becomes spaces, as the parser reads it.
		if segment.Padding > 0 {
			value = strings.Repeat(" ", segment.Padding) + value
		}
		out = append(out, mdLine{text: strings.TrimSuffix(value, "\n"), start: segment.Start})
	}
	return out
}

func (w *mdWalk) tableRow(row ast.Node) {
	start := w.blockStart(row)
	first, last, found := w.extent(row)
	if !found {
		first, last = start, start
	}
	end := w.lineEnd(max(last-1, first))
	tag := mdTableRow
	if _, head := row.(*east.TableHeader); head {
		tag = mdTableHead
	}
	w.add(mdEvent{kind: mdStart, tag: tag, start: w.firstByte(first), end: end})
	for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
		at := start
		if cellFirst, _, ok := w.extent(cell); ok {
			at = cellFirst
		}
		w.add(mdEvent{kind: mdStart, tag: mdTableCell, start: at, end: at})
		w.inlines(cell)
		w.add(mdEvent{kind: mdEnd, tag: mdTableCell, start: at, end: at})
	}
	w.add(mdEvent{kind: mdEnd, tag: tag, start: w.firstByte(first), end: end})
}

// unescaped is a text's characters: backslash escapes and entity and
// numeric references resolved, as the parser reports them.
func unescaped(value []byte) string {
	return string(util.ResolveEntityNames(util.ResolveNumericReferences(util.UnescapePunctuations(value))))
}

func (w *mdWalk) inlines(parent ast.Node) {
	for node := parent.FirstChild(); node != nil; node = node.NextSibling() {
		w.inline(node)
	}
}

func (w *mdWalk) inline(node ast.Node) {
	at := func() int {
		if first, _, found := w.extent(node); found {
			return first
		}
		return w.cursor
	}
	switch n := node.(type) {
	case *ast.Text:
		value := n.Segment.Value(w.source)
		if n.IsRaw() {
			w.add(mdEvent{kind: mdText, text: string(value), start: n.Segment.Start, end: n.Segment.Stop})
		} else if len(value) > 0 {
			start := n.Segment.Start
			// A leading escape's backslash is not part of the text.
			if len(value) > 1 && value[0] == '\\' && util.IsPunct(value[1]) {
				start++
			}
			w.add(mdEvent{kind: mdText, text: unescaped(value), start: start, end: n.Segment.Stop})
		}
		w.cursor = max(w.cursor, n.Segment.Stop)
		switch {
		case n.HardLineBreak():
			w.add(mdEvent{kind: mdHardBreak, start: n.Segment.Stop, end: n.Segment.Stop + 1})
		case n.SoftLineBreak():
			w.add(mdEvent{kind: mdSoftBreak, start: n.Segment.Stop, end: n.Segment.Stop + 1})
		}
	case *ast.String:
		w.add(mdEvent{kind: mdText, text: string(n.Value), start: w.cursor, end: w.cursor})
	case *ast.CodeSpan:
		start, end := w.codeSpanRange(n)
		var value strings.Builder
		for child := n.FirstChild(); child != nil; child = child.NextSibling() {
			if t, ok := child.(*ast.Text); ok {
				value.Write(t.Segment.Value(w.source))
			}
		}
		code := strings.ReplaceAll(value.String(), "\n", " ")
		w.add(mdEvent{kind: mdCode, text: code, start: start, end: end})
		w.cursor = max(w.cursor, end)
	case *ast.Emphasis:
		tag := mdEmphasis
		if n.Level == 2 {
			tag = mdStrong
		}
		start := at()
		w.add(mdEvent{kind: mdStart, tag: tag, start: start, end: start})
		w.inlines(n)
		w.add(mdEvent{kind: mdEnd, tag: tag, start: start, end: start})
	case *ast.Link:
		start := at()
		w.add(mdEvent{kind: mdStart, tag: mdLink, text: string(n.Destination), start: start, end: start})
		w.inlines(n)
		w.add(mdEvent{kind: mdEnd, tag: mdLink, start: start, end: start})
	case *ast.AutoLink:
		start := w.autoLinkStart(n)
		url := string(n.URL(w.source))
		if n.AutoLinkType == ast.AutoLinkEmail && !strings.HasPrefix(strings.ToLower(url), "mailto:") {
			url = "mailto:" + url
		}
		label := string(n.Label(w.source))
		w.add(mdEvent{kind: mdStart, tag: mdLink, text: url, start: start, end: start + len(label) + 2})
		w.add(mdEvent{kind: mdText, text: label, start: start + 1, end: start + 1 + len(label)})
		w.add(mdEvent{kind: mdEnd, tag: mdLink, start: start, end: start + len(label) + 2})
		w.cursor = max(w.cursor, start+len(label)+2)
	case *ast.Image:
		start, end := w.imageRange(n)
		w.add(mdEvent{kind: mdStart, tag: mdImage, text: string(n.Destination), start: start, end: end})
		w.add(mdEvent{kind: mdEnd, tag: mdImage, start: start, end: end})
		w.cursor = max(w.cursor, end)
	case *ast.RawHTML:
		var value strings.Builder
		for index := 0; index < n.Segments.Len(); index++ {
			segment := n.Segments.At(index)
			value.Write(segment.Value(w.source))
		}
		start := n.Segments.At(0).Start
		end := n.Segments.At(n.Segments.Len() - 1).Stop
		w.add(mdEvent{kind: mdInlineHTML, text: value.String(), start: start, end: end})
		w.cursor = max(w.cursor, end)
	case *east.FootnoteLink:
		label := w.footnoteLabel(n.Index)
		marker := append(append([]byte("[^"), label...), ']')
		start := w.cursor
		if index := bytes.Index(w.source[start:], marker); index >= 0 {
			start += index
		}
		w.add(mdEvent{kind: mdFootnoteRef, text: string(label), start: start, end: start + len(marker)})
		w.cursor = start + len(marker)
	}
}

func (w *mdWalk) footnoteLabel(index int) []byte {
	if label, ok := w.defs[index]; ok {
		return label
	}
	return nil
}

func (w *mdWalk) codeSpanRange(n *ast.CodeSpan) (int, int) {
	first, last, found := w.extent(n)
	if !found {
		first, last = w.cursor, w.cursor
	}
	start := first
	if start > 1 && w.source[start-1] == ' ' && w.source[start-2] == '`' {
		start--
	}
	for start > 0 && w.source[start-1] == '`' {
		start--
	}
	end := last
	if end+1 < len(w.source) && w.source[end] == ' ' && w.source[end+1] == '`' {
		end++
	}
	for end < len(w.source) && w.source[end] == '`' {
		end++
	}
	return start, end
}

// imageRange is ![alt](destination) or a reference image as written.
func (w *mdWalk) imageRange(n *ast.Image) (int, int) {
	from := w.cursor
	if first, _, found := w.extent(n); found {
		from = w.lineStart(first)
		for at := first - 1; at >= from; at-- {
			if at+1 < len(w.source) && w.source[at] == '!' && w.source[at+1] == '[' {
				from = at
				break
			}
		}
	}
	start := from
	if index := bytes.Index(w.source[from:], []byte("![")); index >= 0 {
		start = from + index
	}
	// The alt's closing bracket, then a destination or a reference label.
	depth, at := 0, start+1
	for ; at < len(w.source); at++ {
		switch w.source[at] {
		case '\\':
			at++
		case '[':
			depth++
		case ']':
			depth--
		}
		if depth == 0 {
			break
		}
	}
	end := min(at+1, len(w.source))
	if end < len(w.source) && (w.source[end] == '(' || w.source[end] == '[') {
		closer := byte(')')
		if w.source[end] == '[' {
			closer = ']'
		}
		nested := 0
		for scan := end; scan < len(w.source); scan++ {
			switch b := w.source[scan]; {
			case b == '\\':
				scan++
			case b == w.source[end]:
				nested++
			case b == closer:
				nested--
				if nested == 0 {
					return start, scan + 1
				}
			}
		}
	}
	return start, end
}
