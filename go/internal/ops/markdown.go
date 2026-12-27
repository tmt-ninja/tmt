package ops

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Message Markdown as styled, wrapped rows (markdown.rs, markdown/blocks.rs,
// tables.rs, files.rs, inline.rs) over the pulldown-cmark event walk in
// markdown_events.go.

// mdBlock is one logical line before wrapping: a first-line prefix, the
// continuation indent and styled text.
type mdBlock struct {
	prefix      string
	indent      int
	parts       []mdPart
	sourceLine  int
	literal     bool
	codeOrigin  *linkOrigin
	style       tui.Style
	prefixStyle tui.Style
	quoteDepth  int
}

// mdPart is styled source text with an optional link and its occurrence.
type mdPart struct {
	text        string
	style       tui.Style
	source      int
	member      *linkTarget
	occurrence  int
	sourceRange *[2]int
}

func newPart(text string, style tui.Style, source int, member *linkTarget, occurrence int) mdPart {
	return mdPart{text: text, style: style, source: source, member: member, occurrence: occurrence}
}

// atomic: one source reference laid out as a whole caption.
func (p mdPart) atomic() bool {
	return p.member != nil && (p.member.kind == linkFile || p.member.kind == linkCommand || p.member.kind == linkWork || p.member.kind == linkTerminal)
}

func (p mdPart) width() int {
	if p.atomic() {
		return clistyle.DisplayWidth(p.text)
	}
	return charCells(p.text)
}

// charWidth is one character's cells; charCells sums them, as unicode-width does per char.
func charWidth(r rune) int { return clistyle.DisplayWidth(string(r)) }

func charCells(text string) int {
	cells := 0
	for _, r := range text {
		cells += charWidth(r)
	}
	return cells
}

// sourceReference is a file, checklist or work caption over source bytes.
type sourceReference struct {
	start, end int
	target     linkTarget
	label      string
}

// mdFence is a painted fence's language, source range, body and command.
type mdFence struct {
	language   string
	start, end int
	body       *string
	command    *string
}

// mdMapped is painted rows and their zero-based source lines.
type mdMapped struct {
	lines       []tui.Line
	sources     []int
	mentions    [][]paintedLink
	codeOrigins []mdCodeOrigin
	fences      []mdRowFence
	// drawn is the text as message rows, for each way to draw a message; the
	// transcripts of one chat share it.
	drawn map[drawnAs]*drawnBody
}

type mdCodeOrigin struct {
	row    int
	origin linkOrigin
}

type mdRowFence struct {
	row   int
	fence mdFence
}

type mdRenderer struct {
	preserveBreaks bool
	inventory      *boardInventory
	nextMention    int
	source         string
	starts         []int
	sourceLine     int
	look           Look
	blocks         []mdBlock
	fences         []struct {
		block int
		fence mdFence
	}
	current        *mdBlock
	bold, italic   int
	heading, link  bool
	level          int
	linkURL        *string
	linkOccurrence int
	quoteDepth     int
	width          int
	lists          []*uint64
	skipUntil      int
	table          *mdTableBuild
	references     []sourceReference
	nextReference  int
	commands       []commandReference
	nextCommand    int
}

func (r *mdRenderer) style() tui.Style {
	style := r.look.role(clistyle.RoleText)
	if r.quoteDepth > 0 {
		style = r.look.role(clistyle.RoleMuted)
	}
	if r.heading {
		style = style.Patch(r.look.role(clistyle.RoleAccent)).WithModifier(tui.ModifierBold)
		if r.preserveBreaks {
			switch r.level {
			case 1:
				style = style.Patch(r.look.wash(clistyle.RoleAccent, 16)).WithModifier(tui.ModifierUnderlined)
			case 2:
				style = style.Patch(r.look.role(clistyle.RoleReview))
			case 3, 4, 5, 6:
				style = style.Patch(r.look.role(clistyle.RoleText))
			}
		}
	} else if r.bold > 0 {
		style = style.WithModifier(tui.ModifierBold)
	}
	if r.italic > 0 {
		style = style.WithModifier(tui.ModifierItalic)
	}
	if r.link {
		style = style.Patch(r.look.role(clistyle.RoleAccent)).WithModifier(tui.ModifierUnderlined)
	}
	return style
}

func (r *mdRenderer) start(prefix string, indent int) {
	r.finish()
	if r.quoteDepth > 0 {
		prefix = strings.Repeat("▎ ", r.quoteDepth) + prefix
		indent += r.quoteDepth * 2
	}
	role := clistyle.RoleAccent
	if r.quoteDepth > 0 {
		role = clistyle.RoleDim
	}
	r.current = &mdBlock{prefix: prefix, indent: indent, sourceLine: r.sourceLine, quoteDepth: r.quoteDepth, prefixStyle: r.look.role(role)}
}

func (r *mdRenderer) ensure() {
	if r.current == nil {
		indent := len(r.lists) * 2
		r.start(strings.Repeat(" ", indent), indent)
	}
}

// pushURL is text that opens url from the board, in its own occurrence.
func (r *mdRenderer) pushURL(text string, style tui.Style, url string) {
	r.ensure()
	occurrence := r.nextMention
	r.nextMention++
	r.current.parts = append(r.current.parts, newPart(text, style, r.sourceLine, &linkTarget{kind: linkURL, value: url}, occurrence))
}

func (r *mdRenderer) pushReference(reference sourceReference) {
	r.ensure()
	style := r.style()
	if reference.target.kind == linkFile {
		style = style.Patch(r.look.role(clistyle.RoleCode)).Patch(r.look.role(clistyle.RoleTrack))
	}
	target := reference.target
	part := newPart(reference.label, style, r.sourceLine, &target, r.nextMention)
	if part.atomic() {
		part.sourceRange = &[2]int{reference.start, reference.end}
	}
	r.nextMention++
	r.current.parts = append(r.current.parts, part)
}

func (r *mdRenderer) lineOf(at int) int {
	index, _ := slices.BinarySearch(r.starts, at+1)
	return max(index-1, 0)
}

func (r *mdRenderer) text(text string, start, end int) {
	for r.nextReference < len(r.references) && r.references[r.nextReference].end <= start {
		r.nextReference++
	}
	if r.nextReference == len(r.references) || r.references[r.nextReference].start >= end {
		r.prose(text)
		return
	}
	at := start
	for r.nextReference < len(r.references) && r.references[r.nextReference].start < end {
		reference := r.references[r.nextReference]
		if at < reference.start {
			r.prose(r.source[at:reference.start])
		}
		if reference.start >= start {
			r.pushReference(reference)
		}
		at = max(at, reference.end)
		if reference.end > end {
			break
		}
		r.nextReference++
	}
	if at < end {
		r.prose(r.source[at:end])
	}
}

func (r *mdRenderer) continueOnNextSourceLine() {
	if r.current != nil {
		r.current.sourceLine = r.sourceLine + 1
	}
}

func (r *mdRenderer) finish() {
	if r.current != nil {
		r.blocks = append(r.blocks, *r.current)
		r.current = nil
	}
}

func (r *mdRenderer) push(text string, style tui.Style) {
	r.ensure()
	block := r.current
	if r.linkURL != nil {
		block.parts = append(block.parts, newPart(text, style, r.sourceLine, &linkTarget{kind: linkURL, value: *r.linkURL}, r.linkOccurrence))
		return
	}
	at := 0
	for _, mention := range resolveMentions(text, r.inventory) {
		if mention.start > at {
			block.parts = append(block.parts, newPart(text[at:mention.start], style, r.sourceLine, nil, 0))
		}
		linked := style.Patch(r.look.role(clistyle.RoleText)).WithoutModifier(tui.ModifierBold).WithModifier(tui.ModifierUnderlined)
		var target *linkTarget
		switch {
		case mention.terminal != "" && mention.identity == "":
			// An ended or not yet listed terminal says so and is not a link.
		case mention.terminal != "":
			target = &linkTarget{kind: linkTerminal, value: mention.terminal}
		default:
			target = &linkTarget{kind: linkMember, value: mention.identity}
		}
		if target == nil {
			block.parts = append(block.parts, newPart(mention.name, style.Patch(r.look.role(clistyle.RoleMuted)), r.sourceLine, nil, 0))
			at = mention.end
			continue
		}
		block.parts = append(block.parts, newPart(mention.name, linked, r.sourceLine, target, r.nextMention))
		r.nextMention++
		at = mention.end
	}
	if at < len(text) || text == "" {
		block.parts = append(block.parts, newPart(text[at:], style, r.sourceLine, nil, 0))
	}
}

// separate is the blank line between top-level blocks, never before the first.
func (r *mdRenderer) separate() {
	r.finish()
	if len(r.lists) == 0 && len(r.blocks) > 0 {
		r.blocks = append(r.blocks, mdBlock{sourceLine: max(r.sourceLine-1, 0)})
	}
}

// showSource shows a construct exactly as written, one block per line.
func (r *mdRenderer) showSource(start, end int) {
	r.finish()
	raw := strings.TrimRight(r.source[start:end], "\n")
	for offset, line := range strings.Split(raw, "\n") {
		r.current = &mdBlock{sourceLine: r.sourceLine + offset}
		saved := r.sourceLine
		r.sourceLine += offset
		r.push(line, tui.Style{})
		r.finish()
		r.sourceLine = saved
	}
	r.skipUntil = end
}

// inlineEvent is files.rs inline: inline syntax a file reference may hold.
func inlineEvent(e mdEvent) bool {
	switch e.kind {
	case mdCode, mdInlineHTML, mdFootnoteRef:
		return true
	case mdStart, mdEnd:
		return e.tag == mdEmphasis || e.tag == mdStrong || e.tag == mdLink || e.tag == mdImage
	}
	return false
}

func (r *mdRenderer) event(e mdEvent) {
	if e.start < r.skipUntil {
		return
	}
	r.sourceLine = r.lineOf(e.start)
	if inlineEvent(e) {
		index, _ := slices.BinarySearchFunc(r.references, e.start+1, func(reference sourceReference, at int) int { return reference.start - at })
		if index > 0 && e.end <= r.references[index-1].end {
			return
		}
	}
	if r.tableEvent(e) {
		return
	}
	for r.nextCommand < len(r.commands) && r.commands[r.nextCommand].end <= e.start {
		r.nextCommand++
	}
	if r.nextCommand < len(r.commands) && e.kind == mdCode && r.commands[r.nextCommand].start == e.start {
		reference := r.commands[r.nextCommand]
		occurrence := r.nextMention
		r.nextMention++
		if r.current == nil {
			r.start("", 0)
		}
		command := reference.command
		part := newPart(" ▶ "+command.text+" ", r.look.selection(), r.lineOf(reference.contentStart), &linkTarget{kind: linkCommand, command: &command}, occurrence)
		part.sourceRange = &[2]int{reference.contentStart, reference.contentEnd}
		r.current.parts = append(r.current.parts, part)
		r.skipUntil = reference.end
		r.nextCommand++
		return
	}
	switch e.kind {
	case mdStart:
		switch e.tag {
		case mdHTMLBlock, mdFootnoteDefinition:
			r.separate()
			r.showSource(e.start, e.end)
		case mdTable:
			r.separate()
			r.tableStart(e.start, e.end)
		case mdCodeBlock:
			r.separate()
			r.codeBlock(e)
		case mdBlockQuote:
			r.separate()
			r.quoteDepth++
		case mdImage:
			r.push(r.source[e.start:e.end], tui.Style{})
			r.skipUntil = e.end
		case mdHeading:
			r.separate()
			r.heading = true
			r.level = e.level
			r.start("", 0)
		case mdParagraph:
			if r.current == nil {
				r.separate()
			}
		case mdList:
			if len(r.lists) == 0 {
				r.separate()
			} else {
				r.finish()
			}
			var number *uint64
			if e.listStart != nil {
				value := *e.listStart
				number = &value
			}
			r.lists = append(r.lists, number)
		case mdItem:
			depth := max(len(r.lists)-1, 0)
			marker := "• "
			if last := len(r.lists) - 1; last >= 0 && r.lists[last] != nil {
				marker = itoa(int(*r.lists[last])) + ". "
				*r.lists[last]++
			}
			r.start(strings.Repeat(" ", depth*2)+marker, depth*2+utf8.RuneCountInString(marker))
		case mdStrong:
			r.bold++
		case mdEmphasis:
			r.italic++
		case mdLink:
			r.link = styledLinkTarget(e.text)
			r.linkURL = nil
			if _, err := openableLink(e.text); err == nil {
				url := e.text
				r.linkURL, r.linkOccurrence = &url, r.nextMention
				r.nextMention++
			}
		}
	case mdEnd:
		switch e.tag {
		case mdBlockQuote:
			r.finish()
			r.quoteDepth = max(r.quoteDepth-1, 0)
		case mdHeading:
			r.heading = false
			r.level = 0
			r.finish()
		case mdParagraph:
			if len(r.lists) == 0 {
				r.finish()
			}
		case mdList:
			r.finish()
			r.lists = r.lists[:len(r.lists)-1]
		case mdItem:
			r.finish()
		case mdStrong:
			r.bold = max(r.bold-1, 0)
		case mdEmphasis:
			r.italic = max(r.italic-1, 0)
		case mdLink:
			r.link, r.linkURL = false, nil
		}
	case mdText:
		r.text(e.text, e.start, e.end)
	case mdCode:
		r.push(e.text, r.style().Patch(r.look.role(clistyle.RoleCode)).Patch(r.look.role(clistyle.RoleTrack)))
	case mdSoftBreak, mdHardBreak:
		if e.kind == mdSoftBreak && !r.preserveBreaks {
			r.push(" ", r.style())
			return
		}
		indent := 0
		if r.current != nil {
			indent = r.current.indent
		}
		indent = max(indent-r.quoteDepth*2, 0)
		r.start(strings.Repeat(" ", indent), indent)
		r.continueOnNextSourceLine()
	case mdRule:
		r.separate()
		r.blocks = append(r.blocks, mdBlock{parts: []mdPart{newPart("───", r.look.role(clistyle.RoleDim), r.sourceLine, nil, 0)}, sourceLine: r.sourceLine})
	case mdInlineHTML:
		r.push(e.text, tui.Style{})
	default:
		// Footnote references and anything else: as written.
		r.push(r.source[e.start:e.end], tui.Style{})
	}
}

// styledLinkTarget is links.rs styled_target: a destination the board may
// style as a link, without making it an action.
func styledLinkTarget(target string) bool {
	if target == "" || len(target) > 4096 || strings.IndexFunc(target, unicode.IsControl) >= 0 {
		return false
	}
	if _, err := openableLink(target); err == nil {
		return true
	}
	if strings.HasPrefix(target, "/") {
		_, ok := decodeLinkText(target)
		return ok
	}
	if path, ok := strings.CutPrefix(target, "file://"); ok {
		_, decoded := decodeLinkText(path)
		return strings.HasPrefix(path, "/") && decoded
	}
	path, ok := strings.CutPrefix(target, "tmt:")
	if !ok {
		return false
	}
	path, text, _ := strings.Cut(path, "?text=")
	verb, member, hasMember := strings.Cut(path, "/")
	if !slices.Contains([]string{"jump", "back", "talk", "answer", "open", "copy", "annotate"}, verb) ||
		verb == "back" && (hasMember || text != "") || verb != "back" && !hasMember ||
		hasMember && (member == "" || strings.ContainsAny(member, "/?#%") || strings.IndexFunc(member, unicode.IsSpace) >= 0) ||
		!slices.Contains([]string{"talk", "answer", "annotate"}, verb) && text != "" {
		return false
	}
	_, decoded := decodeLinkText(text)
	return decoded
}

func decodeLinkText(text string) (string, bool) {
	var out []byte
	for index := 0; index < len(text); index++ {
		b := text[index]
		if b == '%' {
			if index+2 >= len(text) {
				return "", false
			}
			hi, okHi := hexValue(text[index+1])
			lo, okLo := hexValue(text[index+2])
			if !okHi || !okLo {
				return "", false
			}
			out = append(out, hi*16+lo)
			index += 2
			continue
		}
		out = append(out, b)
	}
	if !utf8.Valid(out) {
		return "", false
	}
	decoded := string(out)
	return decoded, utf8.RuneCountInString(decoded) <= 4000 && strings.IndexFunc(decoded, unicode.IsControl) < 0
}

func hexValue(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	}
	return 0, false
}

// issueLabel is owner/repo#N for a github.com issue or pull URL.
func issueLabel(text string) (string, bool) {
	path, ok := strings.CutPrefix(text, "https://github.com/")
	if !ok {
		if path, ok = strings.CutPrefix(text, "http://github.com/"); !ok {
			return "", false
		}
	}
	if index := strings.IndexAny(path, "?#"); index >= 0 {
		path = path[:index]
	}
	parts := strings.Split(strings.TrimRight(path, "/"), "/")
	if len(parts) != 4 || parts[2] != "issues" && parts[2] != "pull" || parts[3] == "" || strings.Trim(parts[3], "0123456789") != "" {
		return "", false
	}
	for _, part := range parts[:2] {
		if part == "" || strings.IndexFunc(part, func(c rune) bool {
			return !(c < 128 && (unicode.IsLetter(c) || unicode.IsDigit(c)) || c == '-' || c == '_' || c == '.')
		}) >= 0 {
			return "", false
		}
	}
	return parts[0] + "/" + parts[1] + "#" + parts[3], true
}

// prose is inline.rs prose: issue references and bare links in text.
func (r *mdRenderer) prose(text string) {
	style := r.style()
	link := style.Patch(r.look.role(clistyle.RoleText)).WithModifier(tui.ModifierUnderlined)
	emitted, offset := 0, 0
	for _, word := range splitInclusiveSpace(text) {
		whole := wordToken(word)
		spanStart, spanEnd := linkRange(whole)
		bare := r.linkURL == nil && isBareURL(whole[spanStart:spanEnd])
		token, at := whole, offset
		if bare {
			token, at = whole[spanStart:spanEnd], offset+spanStart
		}
		label, labelled := issueLabel(token)
		number, hashed := strings.CutPrefix(token, "#")
		numbered := hashed && number != "" && strings.Trim(number, "0123456789") == ""
		if labelled || numbered || bare {
			if at > emitted {
				r.push(text[emitted:at], style)
			}
			if bare {
				shown, look := token, style.Patch(r.look.role(clistyle.RoleAccent)).WithModifier(tui.ModifierUnderlined)
				if labelled {
					shown, look = label, link
				}
				r.pushURL(shown, look, token)
			} else {
				shown := token
				if labelled {
					shown = label
				}
				r.push(shown, link)
			}
			emitted = at + len(token)
		}
		offset += len(word)
	}
	if emitted < len(text) || text == "" {
		r.push(text[emitted:], style)
	}
}

// scanFiles is files.rs scan: whole-token absolute paths, bare or quoted.
func scanFiles(text string) []sourceReference {
	var found []sourceReference
	at := 0
	for at < len(text) {
		character, size := utf8.DecodeRuneInString(text[at:])
		if unicode.IsSpace(character) {
			at += size
			continue
		}
		start := at
		var quote rune
		if character == '\'' || character == '"' {
			quote = character
			at += size
			for at < len(text) {
				next, nextSize := utf8.DecodeRuneInString(text[at:])
				if next == '\n' || next == '\r' {
					break
				}
				at += nextSize
				if following, ok := firstRuneOf(text[at:]); next == quote && (!ok || unicode.IsSpace(following)) {
					break
				}
			}
		} else {
			for at < len(text) {
				next, nextSize := utf8.DecodeRuneInString(text[at:])
				if unicode.IsSpace(next) {
					break
				}
				at += nextSize
			}
		}
		raw := text[start:at]
		rangeStart, rangeEnd := start, at
		path, ok := "", false
		if quote != 0 {
			inner, hasOpen := strings.CutPrefix(raw, string(quote))
			path, ok = strings.CutSuffix(inner, string(quote))
			ok = ok && hasOpen
		} else {
			bare := strings.TrimLeft(raw, "([{")
			path = strings.TrimRight(bare, ".,;:)]}")
			rangeStart += len(raw) - len(bare)
			rangeEnd = rangeStart + len(path)
			ok = true
		}
		segments := 0
		for _, part := range strings.Split(path, "/") {
			if part != "" {
				segments++
			}
		}
		if ok && strings.HasPrefix(path, "/") && !strings.HasSuffix(path, "/") && strings.IndexFunc(path, unicode.IsControl) < 0 && (quote != 0 || segments >= 2) {
			name := path[strings.LastIndexByte(path, '/')+1:]
			found = append(found, sourceReference{start: rangeStart, end: rangeEnd, target: linkTarget{kind: linkFile, value: path}, label: "⧉ " + sanitize(name)})
		}
	}
	return found
}

// retainProse drops references inside or crossing code, links and literal
// containers; inline syntax wholly inside a path belongs to the path.
func retainProse(references []sourceReference, events []mdEvent) []sourceReference {
	var kept []sourceReference
	for index, keep := range proseMask(references, events) {
		if keep {
			kept = append(kept, references[index])
		}
	}
	return kept
}

// proseMask is which references retainProse keeps.
func proseMask(references []sourceReference, events []mdEvent) []bool {
	var blocked [][2]int
	for _, e := range events {
		switch {
		case e.kind == mdCode || e.kind == mdInlineHTML || e.kind == mdFootnoteRef,
			e.kind == mdStart && (e.tag == mdCodeBlock || e.tag == mdLink || e.tag == mdImage || e.tag == mdHTMLBlock || e.tag == mdFootnoteDefinition):
			blocked = append(blocked, [2]int{e.start, e.end})
		}
	}
	slices.SortStableFunc(blocked, func(a, b [2]int) int { return a[0] - b[0] })
	at, end := 0, 0
	mask := make([]bool, len(references))
	for index, reference := range references {
		admitted := reference.start >= end
		for at < len(blocked) && blocked[at][0] < reference.end {
			block := blocked[at]
			if block[1] > reference.start && (block[0] <= reference.start || block[1] > reference.end) {
				admitted = false
			}
			end = max(end, block[1])
			at++
		}
		mask[index] = admitted
	}
	return mask
}

// checklistReferences are "#Title (a72c)" captions in source order.
func checklistReferences(text string) []sourceReference {
	var references []sourceReference
	base := 0
	for _, line := range strings.SplitAfter(text, "\n") {
		titleStart, chunkStart := 0, 0
		for _, chunk := range strings.SplitAfter(line, ")") {
			end := chunkStart + len(chunk)
			if part, closed := strings.CutSuffix(chunk, ")"); closed {
				if cut := strings.LastIndex(part, " ("); cut >= 0 {
					title, id := part[:cut], part[cut+2:]
					if checklistID(id) {
						titleEnd := chunkStart + len(title)
						words := line[titleStart:titleEnd]
						for index := len(words) - 1; index >= 0; index-- {
							if words[index] != '#' {
								continue
							}
							before, hasBefore := lastRune(words[:index])
							next, hasNext := firstRuneOf(words[index+1:])
							if (!hasBefore || unicode.IsSpace(before) || strings.ContainsRune("([{'\"", before)) && hasNext && !unicode.IsSpace(next) {
								start := titleStart + index
								references = append(references, sourceReference{start: base + start, end: base + end, label: line[start:end],
									target: linkTarget{kind: linkChecklist, value: strings.ToLower(id)}})
								break
							}
						}
						titleStart = end
					}
				}
			}
			chunkStart = end
		}
		base += len(line)
	}
	return references
}

func checklistID(id string) bool {
	if len(id) < 4 || len(id) > 36 {
		return false
	}
	for index := 0; index < len(id); index++ {
		b := id[index]
		if index == 8 || index == 13 || index == 18 || index == 23 {
			if b != '-' {
				return false
			}
		} else if !(b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F') {
			return false
		}
	}
	return true
}

type workMatch struct {
	start, end int
	reference  *workReference
	spelling   string
}

func workMatches(text string, work workReferences) []workMatch {
	type prefixed struct {
		start  int
		prefix string
	}
	var starts []prefixed
	for _, prefix := range []string{"#", pageTokenPrefix, legacyPageTokenPrefix, "colab://"} {
		for at := 0; ; {
			index := strings.Index(text[at:], prefix)
			if index < 0 {
				break
			}
			starts = append(starts, prefixed{at + index, prefix})
			at += index + len(prefix)
		}
	}
	slices.SortStableFunc(starts, func(a, b prefixed) int { return a.start - b.start })
	covered := 0
	var found []workMatch
	for _, candidate := range starts {
		start, prefix := candidate.start, candidate.prefix
		if before, ok := lastRune(text[:start]); start < covered || ok && (unicode.IsLetter(before) || unicode.IsNumber(before) || strings.ContainsRune("#_-/\\", before)) {
			continue
		}
		suffix := text[start+len(prefix):]
		length := 0
		for length < len(suffix) {
			b := suffix[length]
			if !(b < 128 && (unicode.IsLetter(rune(b)) || unicode.IsDigit(rune(b))) || b == '-' || b == '_' || prefix == "colab://" && b == '/') {
				break
			}
			length++
		}
		end := start + len(prefix) + length
		id := suffix[:length]
		if prefix == "colab://" {
			id = text[start:end]
		}
		reference := work.get(id)
		if reference == nil {
			continue
		}
		spelling := reference.token()
		if prefix == "#" {
			spelling = "#" + reference.number
		}
		// A locally sent body already has the caption; it belongs to the link.
		covered = end
		if tail, ok := strings.CutPrefix(text[end:], " ("); ok {
			if tail, ok = strings.CutPrefix(tail, reference.title); ok && strings.HasPrefix(tail, ")") {
				covered = end + len(reference.title) + 3
			}
		}
		found = append(found, workMatch{start: start, end: covered, reference: reference, spelling: spelling})
	}
	return found
}

// expandWorkReferences attaches titles to Talk references, leaving quoted
// and literal source alone; nil when the result would exceed limit.
func expandWorkReferences(text string, work workReferences, limit int) *string {
	if len(text) > limit {
		return nil
	}
	references := workMatches(text, work)
	if len(references) == 0 {
		return &text
	}
	events := markdownEvents(text)
	ranged := make([]sourceReference, len(references))
	for index, reference := range references {
		ranged[index] = sourceReference{start: reference.start, end: reference.end}
	}
	var kept []workMatch
	for index, keep := range proseMask(ranged, events) {
		if keep {
			kept = append(kept, references[index])
		}
	}
	var inert [][2]int
	for _, e := range events {
		if e.kind == mdStart && e.tag == mdBlockQuote {
			inert = append(inert, [2]int{e.start, e.end})
		}
	}
	for _, reference := range checklistReferences(text) {
		inert = append(inert, [2]int{reference.start, reference.end})
	}
	for _, reference := range scanFiles(text) {
		inert = append(inert, [2]int{reference.start, reference.end})
	}
	slices.SortStableFunc(inert, func(a, b [2]int) int { return a[0] - b[0] })
	next, end := 0, 0
	var admitted []workMatch
	for _, reference := range kept {
		for next < len(inert) && inert[next][0] < reference.end {
			end = max(end, inert[next][1])
			next++
		}
		if end <= reference.start {
			admitted = append(admitted, reference)
		}
	}
	length := len(text)
	for _, found := range admitted {
		length = length - (found.end - found.start) + len(found.spelling) + len(found.reference.title) + 3
		if length > limit {
			return nil
		}
	}
	var expanded strings.Builder
	at := 0
	for _, found := range admitted {
		expanded.WriteString(text[at:found.start])
		expanded.WriteString(found.spelling + " (" + found.reference.title + ")")
		at = found.end
	}
	expanded.WriteString(text[at:])
	result := expanded.String()
	return &result
}

type mdFormat int

const (
	formatMarkdown mdFormat = iota
	formatMessage
	formatPlain
)

// renderMarkdown is markdown.rs render_mapped.
func renderMarkdown(text string, width int, look Look, inventory *boardInventory) mdMapped {
	return projectMarkdown(text, width, look, inventory, formatMarkdown, false, nil)
}

// renderConversation keeps authored single newlines without rewriting
// source bytes; a command shows only when sanitizing changed nothing.
func renderConversation(text string, width int, look Look, inventory *boardInventory, work workReferences) mdMapped {
	clean := sanitize(text)
	mapped := projectMarkdown(clean, width, look, inventory, formatMessage, clean == text, work)
	if len(mapped.fences) > 0 {
		recoverFenceBodies(mapped.fences, text, clean)
	}
	return mapped
}

// renderPlain paints text line by line, with member links only.
func renderPlain(text string, width int, look Look, inventory *boardInventory) mdMapped {
	return projectMarkdown(text, width, look, inventory, formatPlain, false, nil)
}

func projectMarkdown(text string, width int, look Look, inventory *boardInventory, format mdFormat, commandsUnchanged bool, work workReferences) mdMapped {
	var references []sourceReference
	if format == formatMessage {
		references = append(references, scanFiles(text)...)
		references = append(references, checklistReferences(text)...)
		if work != nil {
			for _, found := range workMatches(text, work) {
				reference := found.reference
				label := found.spelling + " " + reference.title
				if strings.HasPrefix(reference.number, "colab://") {
					label = reference.title
				}
				target := found.spelling
				if strings.HasPrefix(found.spelling, "#") {
					target = reference.number
				}
				references = append(references, sourceReference{start: found.start, end: found.end, label: label, target: linkTarget{kind: linkWork, value: target}})
			}
		}
		// Earlier references own overlapping bytes; at an equal start the longer one wins.
		slices.SortStableFunc(references, func(a, b sourceReference) int {
			if a.start != b.start {
				return a.start - b.start
			}
			return b.end - a.end
		})
		end := 0
		var kept []sourceReference
		for _, reference := range references {
			if reference.start < end {
				continue
			}
			end = reference.end
			kept = append(kept, reference)
		}
		references = kept
	}
	events := markdownEvents(text)
	if len(references) > 0 {
		references = retainProse(references, events)
	}
	starts := []int{0}
	for index := 0; index < len(text); index++ {
		if text[index] == '\n' {
			starts = append(starts, index+1)
		}
	}
	r := &mdRenderer{preserveBreaks: format != formatMarkdown, inventory: inventory, source: text, starts: starts, look: look,
		width: max(width, 1), references: references}
	if commandsUnchanged {
		r.commands = scanCommands(text)
	}
	if format == formatPlain {
		for source, line := range strings.Split(text, "\n") {
			r.sourceLine = source
			r.push(line, look.role(clistyle.RoleText))
			r.finish()
		}
	} else {
		for _, e := range events {
			r.event(e)
		}
	}
	r.finish()
	var mapped mdMapped
	fence := 0
	for index, block := range r.blocks {
		if fence < len(r.fences) && r.fences[fence].block == index {
			mapped.fences = append(mapped.fences, mdRowFence{len(mapped.lines), r.fences[fence].fence})
			fence++
		}
		origin := block.codeOrigin
		for _, row := range wrapBlock(block, max(width, 1)) {
			if origin != nil {
				mapped.codeOrigins = append(mapped.codeOrigins, mdCodeOrigin{len(mapped.lines), *origin})
			}
			mapped.lines = append(mapped.lines, row.line)
			mapped.sources = append(mapped.sources, row.source)
			mapped.mentions = append(mapped.mentions, row.links)
		}
	}
	return mapped
}

type wrappedRow struct {
	line   tui.Line
	source int
	links  []paintedLink
}

// fitCaption cuts a caption to width, never padding it.
func fitCaption(text string, width int) string {
	return fit(text, min(width, clistyle.DisplayWidth(text)))
}

func spansWidth(spans []tui.Span) int {
	width := 0
	for _, span := range spans {
		width += span.Width()
	}
	return width
}

func spansBytes(spans []tui.Span) int {
	size := 0
	for _, span := range spans {
		size += len(span.Content)
	}
	return size
}

// closingSigns are the full-width marks that never start a row.
const closingSigns = "、。，．：；！？）］｝〕】〉》」』〗〙”"

// closingMarks is the length of the closing marks that text starts with. Those
// of ASCII count only when nothing else follows: ".txt" is no end of a word.
func closingMarks(text string) int {
	rest := strings.TrimLeft(text, closingSigns)
	if strings.Trim(rest, closingSigns+",.;:!?)]}’") == "" {
		return len(text)
	}
	return len(text) - len(rest)
}

// wrapWord is a piece of text that a row takes whole when it can. part is the
// styled part that it is from; marks says that it is only closing marks, right
// behind the word before.
type wrapWord struct {
	mdPart
	part  int
	marks bool
}

// wrapWords cuts parts at spaces, and behind closing marks at the start of a
// part, which belong to the word before.
func wrapWords(parts []mdPart) []wrapWord {
	var words []wrapWord
	glued := false
	for index, part := range parts {
		if part.atomic() {
			words, glued = append(words, wrapWord{part, index, false}), true
			continue
		}
		for _, word := range strings.SplitAfter(part.text, " ") {
			if word == "" {
				continue
			}
			if marks := closingMarks(strings.TrimRight(word, " ")); glued && marks > 0 {
				if strings.TrimRight(word[marks:], " ") == "" {
					marks = len(word)
				}
				words = append(words, wrapWord{newPart(word[:marks], part.style, part.source, part.member, part.occurrence), index, true})
				word = word[marks:]
			}
			if word != "" {
				words = append(words, wrapWord{newPart(word, part.style, part.source, part.member, part.occurrence), index, false})
			}
			glued = !strings.HasSuffix(words[len(words)-1].text, " ")
		}
	}
	return words
}

// marksAfter is the cells of the closing marks right behind a character, with
// rest as what its word still holds.
func marksAfter(words []wrapWord, index int, rest string) int {
	marks := closingMarks(rest)
	cells := charCells(rest[:marks])
	if marks == len(rest) && index+1 < len(words) && words[index+1].marks {
		cells += charCells(strings.TrimRight(words[index+1].text, " "))
	}
	return cells
}

// wrapBlock is greedy word wrap over styled parts: continuation rows take
// the hanging indent, and a word longer than a row splits between characters.
func wrapBlock(block mdBlock, width int) []wrappedRow {
	if block.literal {
		var spans []tui.Span
		var links []paintedLink
		column := 0
		for _, part := range block.parts {
			partWidth := part.width()
			shown := spansBytes(spans)
			var origin *linkOrigin
			if part.sourceRange != nil {
				origin = &linkOrigin{source: *part.sourceRange, shown: [2]int{shown, shown + len(part.text)}}
			}
			if part.member != nil {
				at := column
				if origin != nil {
					at = spansWidth(spans)
				}
				links = append(links, paintedLink{column: at, width: partWidth, target: *part.member, occurrence: part.occurrence, source: origin})
			}
			column += partWidth
			spans = append(spans, tui.StyledSpan(part.text, part.style))
		}
		return []wrappedRow{{line: tui.Line{Spans: spans, Style: block.style}, source: block.sourceLine, links: links}}
	}
	if charCells(block.prefix) >= width {
		var text strings.Builder
		text.WriteString(block.prefix)
		for _, part := range block.parts {
			text.WriteString(part.text)
		}
		return []wrappedRow{{line: tui.StyledLine(fit(text.String(), width), block.prefixStyle), source: block.sourceLine}}
	}
	var rows []wrappedRow
	var links []paintedLink
	line := []tui.Span{tui.StyledSpan(block.prefix, block.prefixStyle)}
	used := charCells(block.prefix)
	start := used
	sourceLine := block.sourceLine
	indent := strings.Repeat("▎ ", block.quoteDepth) + strings.Repeat(" ", max(block.indent-block.quoteDepth*2, 0))
	words := wrapWords(block.parts)
	rowStart := used
	newRow := func(source int) {
		rows = append(rows, wrappedRow{line: tui.LineFromSpans(line...), source: sourceLine, links: links})
		line, links = nil, nil
		sourceLine = source
		line = append(line, tui.StyledSpan(indent, block.prefixStyle))
		used, rowStart = block.indent, block.indent
	}
	for index, word := range words {
		part := word.mdPart
		if part.atomic() {
			caption := fitCaption(part.text, max(width-block.indent, 1))
			used = spansWidth(line)
			captionWidth := clistyle.DisplayWidth(caption)
			if used > start && used+captionWidth+marksAfter(words, index, "") > width {
				newRow(part.source)
			}
			shown := spansBytes(line)
			var origin *linkOrigin
			if part.sourceRange != nil {
				origin = &linkOrigin{source: *part.sourceRange, shown: [2]int{shown, shown + len(caption)}}
			}
			links = append(links, paintedLink{column: used, width: captionWidth, target: *part.member, occurrence: part.occurrence, source: origin})
			line = append(line, tui.StyledSpan(caption, part.style))
			used += captionWidth
			continue
		}
		body := strings.TrimRight(part.text, " ")
		if used > start && !word.marks && used+charCells(body)+marksAfter(words, index, "") > width {
			if last := len(line) - 1; last >= 0 && line[last].Content == " " {
				line[last].Style = line[last].Style.WithoutModifier(tui.ModifierUnderlined)
			}
			newRow(part.source)
		}
		var piece strings.Builder
		for at, character := range body {
			after := 0
			if used > rowStart && closingMarks(string(character)) == 0 {
				_, size := utf8.DecodeRuneInString(body[at:])
				after = marksAfter(words, index, body[at+size:])
			}
			if charWidth(character) > max(width-block.indent, 0) {
				character = '…'
			}
			size := charWidth(character)
			if block.indent+size+after > width {
				after = 0 // no row has room for all of them
			}
			if used+size+after > width {
				line = append(line, tui.StyledSpan(piece.String(), part.style))
				piece.Reset()
				newRow(part.source)
			}
			if part.member != nil {
				if last := len(links) - 1; last >= 0 && links[last].target.equal(*part.member) && links[last].occurrence == part.occurrence && links[last].column+links[last].width == used {
					links[last].width += size
				} else {
					links = append(links, paintedLink{column: used, width: size, target: *part.member, occurrence: part.occurrence})
				}
			}
			piece.WriteRune(character)
			used += size
		}
		line = append(line, tui.StyledSpan(piece.String(), part.style))
		if strings.HasSuffix(part.text, " ") && used < width {
			if part.member != nil {
				links = append(links, paintedLink{column: used, width: 1, target: *part.member, occurrence: part.occurrence})
			}
			line = append(line, tui.StyledSpan(" ", part.style))
			used++
		}
	}
	rows = append(rows, wrappedRow{line: tui.LineFromSpans(line...), source: sourceLine, links: links})
	return rows
}

// wrapStyled wraps application-authored spans with the Markdown cell and
// word rules; literal status text carries no links or markup.
func wrapStyled(line tui.Line, width int) []tui.Line {
	block := mdBlock{}
	for _, span := range line.Spans {
		block.parts = append(block.parts, newPart(span.Content, line.Style.Patch(span.Style), 0, nil, 0))
	}
	rows := wrapBlock(block, max(width, 1))
	lines := make([]tui.Line, len(rows))
	for index, row := range rows {
		lines[index] = row.line
	}
	return lines
}
