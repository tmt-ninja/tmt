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
}

func (c mdConverted) moved(at int) int {
	gone := 0
	for _, r := range c.removed {
		gone += max(min(r[1], at)-r[0], 0)
	}
	return at - gone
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
	start := 0
	for at := 0; at <= len(chars); at++ {
		if at == len(chars) || chars[at] == '\n' {
			nodes = append(nodes, mdParse(chars, start, at, link)...)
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
	var out mdConverted
	for _, r := range removed {
		if n := len(out.removed); n > 0 && out.removed[n-1][1] == r[0] {
			out.removed[n-1][1] = r[1]
		} else {
			out.removed = append(out.removed, r)
		}
	}
	for _, m := range marks {
		m.from, m.to = out.moved(m.from), out.moved(m.to)
		if m.from < m.to {
			out.marks = append(out.marks, m)
		}
	}
	slices.SortFunc(out.marks, func(a, b mdMark) int {
		return cmp.Or(cmp.Compare(a.from, b.from), cmp.Compare(a.to, b.to), strings.Compare(a.mark, b.mark), strings.Compare(a.value, b.value))
	})
	return out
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

func mdRun(chars []rune, at, end int) int {
	n := 0
	for at+n < end && chars[at+n] == chars[at] {
		n++
	}
	return n
}

func mdSkip(chars []rune, at, end int) (int, bool) {
	switch chars[at] {
	case '\\':
		if at+1 < end && strings.ContainsRune(escapable, chars[at+1]) {
			return at + 2, true
		}
	case '`':
		if close, ok := mdCodeClose(chars, at, end); ok {
			return close + 1, true
		}
	}
	return 0, false
}

func mdCodeClose(chars []rune, open, end int) (int, bool) {
	if mdRun(chars, open, end) != 1 {
		return 0, false
	}
	for at := open + 1; at < end; {
		if chars[at] != '`' {
			at++
			continue
		}
		n := mdRun(chars, at, end)
		if n == 1 && at > open+1 {
			return at, true
		}
		at += n
	}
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

func mdPairClose(chars []rune, open, n, end int) (int, bool) {
	c := chars[open]
	for at := open + n; at < end; {
		if next, ok := mdSkip(chars, at, end); ok {
			at = next
			continue
		}
		if chars[at] != c {
			at++
			continue
		}
		found := mdRun(chars, at, end)
		flanked := !unicode.IsSpace(chars[at-1]) && (c != '_' || !mdWord(chars, at+found))
		if found == n && at > open+n && flanked {
			return at, true
		}
		at += found
	}
	return 0, false
}

func mdBracketMid(chars []rune, open, end int) (int, bool) {
	for at := open + 1; at < end; {
		if next, ok := mdSkip(chars, at, end); ok {
			at = next
			continue
		}
		switch chars[at] {
		case ']':
			return at, at > open+1
		case '[':
			return 0, false
		}
		at++
	}
	return 0, false
}

func mdLinkTail(chars []rune, mid, end int, link func(string) bool) (int, string, bool) {
	depth := 0
	for at := mid + 2; at < end; at++ {
		switch c := chars[at]; {
		case c == '(':
			depth++
		case c == ')' && depth == 0:
			url := string(chars[mid+2 : at])
			return at, url, link(url)
		case c == ')':
			depth--
		case unicode.IsSpace(c) || unicode.IsControl(c):
			return 0, "", false
		}
	}
	return 0, "", false
}

func mdSpanTail(chars []rune, mid, end int) (int, []mdMark, bool) {
	close := -1
	for at := mid + 2; at < end; at++ {
		if chars[at] == '}' {
			close = at
			break
		}
	}
	if close < 0 {
		return 0, nil, false
	}
	var out []mdMark
	for _, class := range strings.Split(string(chars[mid+2:close]), " ") {
		if class == "" {
			continue
		}
		name, ok := strings.CutPrefix(class, ".")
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

// mdParse finds the constructs in [from, end), one line, left to right.
func mdParse(chars []rune, from, end int, link func(string) bool) []mdNode {
	var nodes []mdNode
	for at := from; at < end; {
		c := chars[at]
		switch {
		case c == '\\' && at+1 < end && strings.ContainsRune(escapable, chars[at+1]):
			nodes = append(nodes, mdNode{kind: 'e', open: at})
			at += 2
		case c == '`':
			if close, ok := mdCodeClose(chars, at, end); ok {
				nodes = append(nodes, mdNode{kind: 'c', open: at, end: close})
				at = close + 1
			} else {
				at += mdRun(chars, at, end)
			}
		case c == '[':
			mid, ok := mdBracketMid(chars, at, end)
			var close int
			var tail []mdMark
			if ok && mid+1 < end && chars[mid+1] == '(' {
				var url string
				close, url, ok = mdLinkTail(chars, mid, end, link)
				tail = []mdMark{{mark: "link", value: url}}
			} else if ok && mid+1 < end && chars[mid+1] == '{' {
				close, tail, ok = mdSpanTail(chars, mid, end)
			} else {
				ok = false
			}
			if ok {
				nodes = append(nodes, mdNode{kind: 'b', open: at, mid: mid, end: close, tail: tail, children: mdParse(chars, at+1, mid, link)})
				at = close + 1
			} else {
				at++
			}
		case c == '*' || c == '_' || c == '~':
			n := mdRun(chars, at, end)
			opens := at+n < end && !unicode.IsSpace(chars[at+n]) && (c != '_' || at == 0 || !mdWord(chars, at-1))
			mark := mdPairMark(c, n)
			close, ok := 0, false
			if mark != "" && opens {
				close, ok = mdPairClose(chars, at, n, end)
			}
			if ok {
				nodes = append(nodes, mdNode{kind: 'p', open: at, len: n, end: close, mark: mark, children: mdParse(chars, at+n, close, link)})
				at = close + n
			} else {
				at += n
			}
		default:
			at++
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

func (r *richText) splice(from, to int) {
	r.chars = slices.Delete(r.chars, from, to)
	for i, a := range r.attrs {
		if a != nil {
			r.attrs[i] = slices.Delete(a, from, to)
		}
	}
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
	for _, span := range slices.Backward(c.removed) {
		r.splice(span[0], span[1])
	}
	for _, m := range c.marks {
		r.format(m.from, m.to, m.mark, cmp.Or(m.value, "true"))
	}
	out := make([][2]int, len(written))
	for i, w := range written {
		out[i] = [2]int{c.moved(w[0]), c.moved(w[1])}
	}
	return out
}

// autolink links each bare http(s) URL touching a written span (#7202).
func (r *richText) autolink(written [][2]int) {
	breaks := func(c rune) bool { return unicode.IsControl(c) || unicode.IsSpace(c) }
	chars := r.chars
	for at := 0; at < len(chars); {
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
		token := string(chars[start:end])
		if strings.HasPrefix(token, "https://") || strings.HasPrefix(token, "http://") {
			stop := end
			for stop > start {
				count := func(c rune) int { return strings.Count(string(chars[start:stop]), string(c)) }
				last := chars[stop-1]
				unmatched := last == ')' && count('(') < count(')') || last == ']' && count('[') < count(']')
				if !unmatched && !strings.ContainsRune(".,;:!?*>\"'", last) {
					break
				}
				stop--
			}
			url := string(chars[start:stop])
			covered := false
			for i := start; i < stop; i++ {
				covered = covered || r.has("code", i) || r.has("link", i)
			}
			if safeURL(url, "https://", "http://") && !covered && touches(written, start, stop) {
				r.format(start, stop, "link", url)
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
