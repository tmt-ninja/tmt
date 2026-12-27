package colabschema

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
)

// Inline Markdown in written text (#7218), the rule the native serve
// applies to an op with markdown: true and the browser applies to typed and
// pasted text. blocks-v1.json (markdown, autolink) holds the shared cases.
//
//   - **bold**, *italic*, _italic_, ~~strike~~ and `code` (code content is literal).
//   - [text](url) when the URL passes the link rule, and the Pandoc span
//     [text]{.class ...} with .underline, .color-<name> and .highlight-<name>.
//   - A delimiter run counts only at its exact length; an opener is followed by
//     a non-space and a closer preceded by one; _ never opens or closes inside a
//     word. Nothing crosses a line feed.
//   - \ before one of \ * _ ` ~ [ ] { } ( ) > - keeps that character literal.
//
// Only a construct with a character in a written span converts, and none
// under a code mark. Offsets count scalar values.

const escapable = "\\*_`~[]{}()>-"

type mdMark struct {
	from, to int
	mark     string
	value    string
}

type mdNode struct {
	kind                byte // e escape, p pair, c code, b bracket
	open, len, mid, end int  // end: the closer's offset (pair, code) or the bracket's close
	mark                string
	tail                []mdMark // a bracket's marks (positions unset)
	children            []mdNode
}

func (n mdNode) extent() (int, int) {
	switch n.kind {
	case 'e':
		return n.open, n.open + 2
	case 'p':
		return n.open, n.end + n.len
	}
	return n.open, n.end + 1
}

// mdConverted is what converting the written constructs does: the source
// ranges to remove (ascending, disjoint) and the marks to add, on the text
// as it is once they are removed.
type mdConverted struct {
	removed [][2]int
	marks   []mdMark
	steps   int // what it took
}

// mover tells where a place moves to. Places are asked for in any order.
func (c mdConverted) mover() func(at int) int {
	gone := make([]int, len(c.removed)+1) // before each range
	for i, r := range c.removed {
		gone[i+1] = gone[i] + r[1] - r[0]
	}
	return func(at int) int {
		i, _ := slices.BinarySearchFunc(c.removed, at, func(r [2]int, at int) int { return cmp.Compare(r[1], at) })
		if i < len(c.removed) {
			return at - gone[i] - max(at-c.removed[i][0], 0)
		}
		return at - gone[i]
	}
}

func touches(written [][2]int, from, to int) bool {
	for _, w := range written {
		if w[0] < w[1] && from < w[1] && to > w[0] {
			return true
		}
	}
	return false
}

func mdConvert(chars []rune, coded func(int) bool, written [][2]int, link func(string) bool) mdConverted {
	var nodes []mdNode
	start, steps := 0, 0
	for at := 0; at <= len(chars); at++ {
		if at == len(chars) || chars[at] == '\n' {
			// Nothing crosses a line feed, so only a written line can convert.
			if touches(written, start, at) {
				line := &mdLine{chars: chars[start:at], link: link}
				nodes = append(nodes, mdShift(line.parse(0, at-start), start)...)
				steps += at - start + 8*line.steps
			}
			start = at + 1
		}
	}
	var removed [][2]int
	var marks []mdMark
	for _, node := range nodes {
		from, to := node.extent()
		if !touches(written, from, to) {
			continue
		}
		covered := false
		for i := from; i < to; i++ {
			covered = covered || coded(i)
		}
		if !covered {
			mdEmit(node, &removed, &marks)
		}
	}
	slices.SortFunc(removed, func(a, b [2]int) int { return cmp.Or(cmp.Compare(a[0], b[0]), cmp.Compare(a[1], b[1])) })
	out := mdConverted{steps: steps}
	for _, r := range removed {
		if n := len(out.removed); n > 0 && out.removed[n-1][1] == r[0] {
			out.removed[n-1][1] = r[1]
		} else {
			out.removed = append(out.removed, r)
		}
	}
	moved := out.mover()
	for _, m := range marks {
		m.from, m.to = moved(m.from), moved(m.to)
		if m.from < m.to {
			out.marks = append(out.marks, m)
		}
	}
	slices.SortFunc(out.marks, func(a, b mdMark) int {
		return cmp.Or(cmp.Compare(a.from, b.from), cmp.Compare(a.to, b.to), strings.Compare(a.mark, b.mark), strings.Compare(a.value, b.value))
	})
	return out
}

func mdShift(nodes []mdNode, by int) []mdNode {
	for i := range nodes {
		n := &nodes[i]
		n.open, n.mid, n.end = n.open+by, n.mid+by, n.end+by
		mdShift(n.children, by)
	}
	return nodes
}

func mdEmit(n mdNode, removed *[][2]int, marks *[]mdMark) {
	switch n.kind {
	case 'e':
		*removed = append(*removed, [2]int{n.open, n.open + 1})
	case 'p':
		*removed = append(*removed, [2]int{n.open, n.open + n.len}, [2]int{n.end, n.end + n.len})
		*marks = append(*marks, mdMark{n.open + n.len, n.end, n.mark, ""})
	case 'c':
		*removed = append(*removed, [2]int{n.open, n.open + 1}, [2]int{n.end, n.end + 1})
		*marks = append(*marks, mdMark{n.open + 1, n.end, "code", ""})
	case 'b':
		*removed = append(*removed, [2]int{n.open, n.open + 1}, [2]int{n.mid, n.end + 1})
		for _, m := range n.tail {
			*marks = append(*marks, mdMark{n.open + 1, n.mid, m.mark, m.value})
		}
	}
	for _, child := range n.children {
		mdEmit(child, removed, marks)
	}
}

// mdLine is one line while it is parsed. Each scan for the end of a construct
// that finds none leaves a note where it was, so that the next one stops there:
// the work grows with the line and no faster.
type mdLine struct {
	chars []rune
	link  func(string) bool
	// The length of the run of one character from each place, for long ones, and
	// the offset of the first ) after it that nothing opened, or -1; both on
	// first use.
	runs, parens []int32
	braces       []int32 // the next } from each place, or -1
	steps        int     // of scans without an end
}

// mdScan is one parse of a part of the line, up to end.
type mdScan struct {
	*mdLine
	from, end int
	// Where, after from, a scan went without an end: for the closer of code, and
	// of the pairs * ** _ ~~.
	failed [5][]bool
}

func (l *mdLine) run(at, end int) int {
	n := 1
	for n < 8 && at+n < end && l.chars[at+n] == l.chars[at] {
		n++
	}
	if n < 8 {
		return n
	}
	if l.runs == nil {
		l.runs = make([]int32, len(l.chars))
		for i := len(l.chars) - 1; i >= 0; i-- {
			l.runs[i] = 1
			if i+1 < len(l.chars) && l.chars[i+1] == l.chars[i] {
				l.runs[i] += l.runs[i+1]
			}
		}
	}
	return min(int(l.runs[at]), end-at)
}

// note keeps the places that a scan went through without an end.
func (p *mdScan) note(kind int, places []int32) {
	if p.failed[kind] == nil {
		p.failed[kind] = make([]bool, p.end-p.from)
	}
	p.steps += len(places)
	for _, at := range places {
		p.failed[kind][int(at)-p.from] = true
	}
}

func (p *mdScan) fails(kind, at int) bool { return p.failed[kind] != nil && p.failed[kind][at-p.from] }

func (p *mdScan) skip(at int) (int, bool) {
	switch p.chars[at] {
	case '\\':
		if at+1 < p.end && strings.ContainsRune(escapable, p.chars[at+1]) {
			return at + 2, true
		}
	case '`':
		if close, ok := p.codeClose(at); ok {
			return close + 1, true
		}
	}
	return 0, false
}

func (p *mdScan) codeClose(open int) (int, bool) {
	if p.run(open, p.end) != 1 {
		return 0, false
	}
	var places []int32
	for at := open + 1; at < p.end && !p.fails(0, at); {
		places = append(places, int32(at))
		if p.chars[at] != '`' {
			at++
			continue
		}
		n := p.run(at, p.end)
		if n == 1 && at > open+1 {
			return at, true
		}
		at += n
	}
	p.note(0, places)
	return 0, false
}

func mdWord(chars []rune, at int) bool {
	return at >= 0 && at < len(chars) && (unicode.IsLetter(chars[at]) || unicode.IsNumber(chars[at]))
}

func mdPairMark(c rune, n int) string {
	switch {
	case (c == '*' || c == '_') && n == 1:
		return "italic"
	case c == '*' && n == 2:
		return "bold"
	case c == '~' && n == 2:
		return "strike"
	}
	return ""
}

func (p *mdScan) pairClose(open, n int) (int, bool) {
	c := p.chars[open]
	kind := 1
	switch {
	case c == '*' && n == 2:
		kind = 2
	case c == '_':
		kind = 3
	case c == '~':
		kind = 4
	}
	var places []int32
	for at := open + n; at < p.end && !p.fails(kind, at); {
		places = append(places, int32(at))
		if next, ok := p.skip(at); ok {
			at = next
			continue
		}
		if p.chars[at] != c {
			at++
			continue
		}
		found := p.run(at, p.end)
		flanked := !unicode.IsSpace(p.chars[at-1]) && (c != '_' || !mdWord(p.chars, at+found))
		if found == n && at > open+n && flanked {
			return at, true
		}
		at += found
	}
	p.note(kind, places)
	return 0, false
}

func (p *mdScan) bracketMid(open int) (int, bool) {
	for at := open + 1; at < p.end; {
		if next, ok := p.skip(at); ok {
			at = next
			continue
		}
		switch p.chars[at] {
		case ']':
			return at, at > open+1
		case '[':
			return 0, false
		}
		at++
	}
	return 0, false
}

func (p *mdScan) linkTail(mid int) (int, string, bool) {
	if p.parens == nil {
		p.parens = make([]int32, len(p.chars)+1)
		p.parens[len(p.chars)] = -1
		for i := len(p.chars) - 1; i >= 0; i-- {
			switch c := p.chars[i]; {
			case c == ')':
				p.parens[i] = int32(i)
			case unicode.IsSpace(c) || unicode.IsControl(c):
				p.parens[i] = -1
			case c == '(' && p.parens[i+1] >= 0:
				p.parens[i] = p.parens[p.parens[i+1]+1]
			default:
				p.parens[i] = p.parens[i+1]
			}
		}
	}
	at := mid + 2
	if at >= p.end || p.parens[at] < 0 || int(p.parens[at]) >= p.end {
		return 0, "", false
	}
	close := int(p.parens[at])
	if close-at > linkBytes {
		return 0, "", false
	}
	p.steps += close - at
	url := string(p.chars[at:close])
	return close, url, p.link(url)
}

func (p *mdScan) spanTail(mid int) (int, []mdMark, bool) {
	if p.braces == nil {
		p.braces = make([]int32, len(p.chars)+1)
		p.braces[len(p.chars)] = -1
		for i := len(p.chars) - 1; i >= 0; i-- {
			if p.braces[i] = p.braces[i+1]; p.chars[i] == '}' {
				p.braces[i] = int32(i)
			}
		}
	}
	if mid+2 >= p.end || p.braces[mid+2] < 0 || int(p.braces[mid+2]) >= p.end {
		return 0, nil, false
	}
	close := int(p.braces[mid+2])
	var out []mdMark
	for at := mid + 2; at < close; at++ {
		if p.chars[at] == ' ' {
			continue
		}
		from := at
		for at < close && p.chars[at] != ' ' {
			if at++; at-from > len(".highlight-")+16 {
				return 0, nil, false // longer than any name
			}
		}
		name, ok := strings.CutPrefix(string(p.chars[from:at]), ".")
		if !ok {
			return 0, nil, false
		}
		m := mdMark{mark: "underline"}
		if name != "underline" {
			if color, ok := strings.CutPrefix(name, "color-"); ok {
				m = mdMark{mark: "color", value: color}
			} else if hue, ok := strings.CutPrefix(name, "highlight-"); ok {
				m = mdMark{mark: "highlight", value: hue}
			} else {
				return 0, nil, false
			}
			if !slices.Contains(palette, m.value) {
				return 0, nil, false
			}
		}
		if slices.ContainsFunc(out, func(seen mdMark) bool { return seen.mark == m.mark }) {
			return 0, nil, false
		}
		out = append(out, m)
	}
	return close, out, len(out) > 0
}

// mdOpens has the characters that a construct can begin with.
var mdOpens = func() (all [128]bool) {
	for _, c := range "\\`[*_~" {
		all[c] = true
	}
	return all
}()

// parse finds the constructs in [from, end), left to right.
func (l *mdLine) parse(from, end int) []mdNode {
	p := &mdScan{mdLine: l, from: from, end: end}
	chars := l.chars
	var nodes []mdNode
	for at := from; at < end; {
		c := chars[at]
		switch {
		case c == '\\' && at+1 < end && strings.ContainsRune(escapable, chars[at+1]):
			nodes = append(nodes, mdNode{kind: 'e', open: at})
			at += 2
		case c == '`':
			if close, ok := p.codeClose(at); ok {
				nodes = append(nodes, mdNode{kind: 'c', open: at, end: close})
				at = close + 1
			} else {
				at += p.run(at, end)
			}
		case c == '[':
			mid, ok := p.bracketMid(at)
			var close int
			var tail []mdMark
			if ok && mid+1 < end && chars[mid+1] == '(' {
				var url string
				close, url, ok = p.linkTail(mid)
				tail = []mdMark{{mark: "link", value: url}}
			} else if ok && mid+1 < end && chars[mid+1] == '{' {
				close, tail, ok = p.spanTail(mid)
			} else {
				ok = false
			}
			if ok {
				nodes = append(nodes, mdNode{kind: 'b', open: at, mid: mid, end: close, tail: tail, children: l.parse(at+1, mid)})
				at = close + 1
			} else {
				at++
			}
		case c == '*' || c == '_' || c == '~':
			n := p.run(at, end)
			opens := at+n < end && !unicode.IsSpace(chars[at+n]) && (c != '_' || at == 0 || !mdWord(chars, at-1))
			mark := mdPairMark(c, n)
			close, ok := 0, false
			if mark != "" && opens {
				close, ok = p.pairClose(at, n)
			}
			if ok {
				nodes = append(nodes, mdNode{kind: 'p', open: at, len: n, end: close, mark: mark, children: l.parse(at+n, close)})
				at = close + n
			} else {
				at += n
			}
		default:
			for at++; at < end && (chars[at] >= int32(len(mdOpens)) || !mdOpens[chars[at]]); {
				at++
			}
		}
	}
	return nodes
}

// Markdown that changes the kind of a paragraph rather than marking its text.
const (
	markerQuote   = "quote"
	markerDivider = "divider"
)

func blockMarker(chars []rune, coded func(int) bool, written [][2]int) string {
	kind, end := "", 0
	switch {
	case len(chars) > 2 && chars[0] == '>' && chars[1] == ' ' && strings.TrimSpace(string(chars[2:])) != "":
		kind, end = markerQuote, 2
	case len(chars) >= 3 && string(chars[:3]) == "---" && strings.Trim(string(chars[3:]), " \t\r\n") == "":
		kind, end = markerDivider, 3
	default:
		return ""
	}
	touched := false
	for _, w := range written {
		touched = touched || w[0] < w[1] && w[0] < end
	}
	for i := 0; i < end; i++ {
		if coded(i) {
			return ""
		}
	}
	if !touched {
		return ""
	}
	return kind
}

// richText is a text and, per mark, each character's value ("" for none).
type richText struct {
	chars []rune
	attrs [][]string
	steps int // what conversions of it took
}

func richOf(value fieldsMap) richText {
	r := richText{chars: []rune(stringOf(value["s"])), attrs: make([][]string, len(marks))}
	list, _ := value["marks"].([]any)
	for _, raw := range list {
		m := obj(raw)
		i := slices.Index(marks, stringOf(m["mark"]))
		from, _ := jsonUint(m["from"])
		to, _ := jsonUint(m["to"])
		if i < 0 || to > uint64(len(r.chars)) {
			continue
		}
		if r.attrs[i] == nil {
			r.attrs[i] = make([]string, len(r.chars))
		}
		for j := from; j < to; j++ {
			r.attrs[i][j] = cmp.Or(stringOf(m["value"]), "true")
		}
	}
	return r
}

func (r richText) value() fieldsMap { return markedText(string(r.chars), r.attrs) }

func (r richText) has(mark string, at int) bool {
	a := r.attrs[slices.Index(marks, mark)]
	return a != nil && a[at] != ""
}

// remove takes out ranges in ascending order.
func (r *richText) remove(ranges [][2]int) {
	r.chars = without(r.chars, ranges)
	for i, a := range r.attrs {
		if a != nil {
			r.attrs[i] = without(a, ranges)
		}
	}
}

func without[T any](all []T, ranges [][2]int) []T {
	kept, from := all[:0], 0
	for _, r := range ranges {
		kept = append(kept, all[from:r[0]]...)
		from = r[1]
	}
	return append(kept, all[from:]...)
}

func (r *richText) format(from, to int, mark, value string) {
	i := slices.Index(marks, mark)
	if r.attrs[i] == nil {
		r.attrs[i] = make([]string, len(r.chars))
	}
	for j := from; j < to; j++ {
		r.attrs[i][j] = value
	}
}

// markdown converts the inline Markdown touching the written spans and
// returns the spans where they moved to.
func (r *richText) markdown(written [][2]int) [][2]int {
	c := mdConvert(r.chars, func(at int) bool { return r.has("code", at) }, written, func(url string) bool { return ValidMarkValue("link", url) })
	r.steps += c.steps
	if len(c.removed) == 0 {
		return written
	}
	r.remove(c.removed)
	for _, m := range c.marks {
		r.format(m.from, m.to, m.mark, cmp.Or(m.value, "true"))
	}
	moved := c.mover()
	out := make([][2]int, len(written))
	for i, w := range written {
		out[i] = [2]int{moved(w[0]), moved(w[1])}
	}
	return out
}

// autolink links each bare http(s) URL touching a written span (#7202).
func (r *richText) autolink(written [][2]int) {
	breaks := func(c rune) bool {
		if c > ' ' && c < 0x7f {
			return false
		}
		return unicode.IsControl(c) || unicode.IsSpace(c)
	}
	chars := r.chars
	code, link := r.attrs[slices.Index(marks, "code")], r.attrs[slices.Index(marks, "link")]
	written = slices.SortedFunc(slices.Values(written), func(a, b [2]int) int { return cmp.Compare(a[0], b[0]) })
	at := 0
	for next := 0; at < len(chars); {
		// Go on at the word that the next written span begins in.
		for next < len(written) && (written[next][0] >= written[next][1] || written[next][1] <= at) {
			next++
		}
		if next == len(written) {
			break
		}
		if from := written[next][0]; from > at {
			for from > at && !breaks(chars[from-1]) {
				from--
			}
			at = from
		}
		if breaks(chars[at]) {
			at++
			continue
		}
		end := at
		for end < len(chars) && !breaks(chars[end]) {
			end++
		}
		start := at
		for start < end && strings.ContainsRune("([<\"'", chars[start]) {
			start++
		}
		token := string(chars[start:min(start+8, end)])
		if strings.HasPrefix(token, "https://") || strings.HasPrefix(token, "http://") {
			stop := end
			r.steps += 8 * (end - start)
			round, square := 0, 0 // how many more open than close
			for _, c := range chars[start:end] {
				switch c {
				case '(':
					round++
				case ')':
					round--
				case '[':
					square++
				case ']':
					square--
				}
			}
			for stop > start {
				last := chars[stop-1]
				if last == ')' && round < 0 {
					round++
				} else if last == ']' && square < 0 {
					square++
				} else if !strings.ContainsRune(".,;:!?*>\"'", last) {
					break
				}
				stop--
			}
			url := string(chars[start:stop])
			if !safeURL(url, "https://", "http://") || !touches(written, start, stop) {
				at = end
				continue
			}
			covered := false
			for i := start; i < stop; i++ {
				covered = covered || code != nil && code[i] != "" || link != nil && link[i] != ""
			}
			if !covered {
				r.format(start, stop, "link", url)
				link = r.attrs[slices.Index(marks, "link")]
			}
		}
		at = end
	}
}

// inlineWritten converts the Markdown, then links the bare URLs, in what an
// op wrote, as it asked.
func inlineWritten(op fieldsMap, value fieldsMap, written [][2]int) (fieldsMap, error) {
	markdown, autolink, err := inlineFlags(op)
	if err != nil || !markdown && !autolink {
		return value, err
	}
	r := richOf(value)
	if markdown {
		written = r.markdown(written)
	}
	if autolink {
		r.autolink(written)
	}
	return r.value(), nil
}

func inlineFlags(op fieldsMap) (markdown, autolink bool, err error) {
	for _, f := range []struct {
		key string
		out *bool
	}{{"markdown", &markdown}, {"autolink", &autolink}} {
		if v, ok := op[f.key]; ok {
			b, isBool := v.(bool)
			if !isBool {
				return false, false, ErrInvalid
			}
			*f.out = b
		}
	}
	return markdown, autolink, nil
}
