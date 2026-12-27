package pagecheck

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// The static-source counterpart of the renderer's collect, headingSelector
// and quoteRange, ported from Rust's page_check::anchors for the page
// summary.

// ThreadQuote is one live thread's quote anchor; Key names the thread.
type ThreadQuote struct {
	Key, Exact, Prefix, Suffix string
}

var errSummaryBudget = errors.New("summary budget")

func summaryWhitespace(c rune) bool {
	return c >= 0x09 && c <= 0x0d || c == ' ' || c == 0xa0 || c == 0x1680 || c >= 0x2000 && c <= 0x200a || c == 0x2028 || c == 0x2029 || c == 0x202f || c == 0x205f || c == 0x3000 || c == 0xfeff
}

func nodeAttr(n *html.Node, key string) (string, bool) {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val, true
		}
	}
	return "", false
}

// excludedNode matches the renderer's collect(): text the reader never sees.
func excludedNode(n *html.Node) bool {
	switch n.Data {
	case "head", "script", "style", "template", "noscript", "tmt-thread-ref":
		return true
	}
	for _, key := range []string{"hidden", "data-colab-highlight", "data-colab-image"} {
		if _, ok := nodeAttr(n, key); ok {
			return true
		}
	}
	return false
}

// within reports whether node is element or one of its descendants.
func within(element, node *html.Node) bool {
	for n := node; n != nil; n = n.Parent {
		if n == element {
			return true
		}
	}
	return false
}

func parentElement(n *html.Node) *html.Node {
	for p := n.Parent; p != nil; p = p.Parent {
		if p.Type == html.ElementNode {
			return p
		}
	}
	return nil
}

type point struct {
	c    rune
	node *html.Node
}

// SummaryAnchors associates the page's threads with its questions, reviews
// and readings by their quotes: for each block, the "writer:thread" keys
// whose quote falls in it. A block absent from the map has no exact
// heading in the page text.
func SummaryAnchors(source string, report Report, threads []ThreadQuote) (map[string][]string, error) {
	return summaryAnchorsUntil(source, report, threads, time.Now().Add(200*time.Millisecond))
}

func summaryAnchorsUntil(source string, report Report, threads []ThreadQuote, until time.Time) (map[string][]string, error) {
	expired := func() bool { return !time.Now().Before(until) }
	if expired() {
		return nil, errSummaryBudget
	}
	anchors := map[string][]string{}
	if len(report.Questions) == 0 && len(report.Reviews) == 0 && len(report.Readings) == 0 {
		return anchors, nil
	}
	context := &html.Node{Type: html.ElementNode, DataAtom: atom.Template, Data: "template"}
	roots, err := html.ParseFragmentWithOptions(strings.NewReader(source), context, html.ParseOptionEnableScripting(false))
	if err != nil {
		return nil, err
	}
	admitted := map[string]bool{}
	for _, q := range report.Questions {
		admitted[q.ID] = true
	}
	var points []point
	var elements []*html.Node
	white, textNodes := false, 0
	var walk func(n *html.Node, hidden bool) error
	walk = func(n *html.Node, hidden bool) error {
		if expired() {
			return errSummaryBudget
		}
		switch n.Type {
		case html.ElementNode:
			elements = append(elements, n)
			hidden = hidden || excludedNode(n)
			// resolveQuestions hides an admitted question's choices.
			if _, choice := nodeAttr(n, "data-choice"); choice {
				if _, question := nodeAttr(n, "data-question"); !question {
					if p := parentElement(n); p != nil && p.Data == "tmt-question" {
						if id, _ := nodeAttr(p, "data-id"); admitted[id] {
							hidden = true
						}
					}
				}
			}
		case html.TextNode:
			if textNodes++; textNodes > 20_000 {
				return errSummaryBudget
			}
			if hidden {
				return nil
			}
			owner := parentElement(n)
			chars := 0
			for _, c := range n.Data {
				if chars%128 == 0 && expired() {
					return errSummaryBudget
				}
				chars++
				if summaryWhitespace(c) {
					if !white && len(points) > 0 {
						points = append(points, point{' ', owner})
					}
					white = true
				} else {
					points = append(points, point{c, owner})
					white = false
				}
				if len(points) > 256*1024 {
					return errSummaryBudget
				}
			}
			return nil
		default:
			return nil
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if err := walk(c, hidden); err != nil {
				return err
			}
		}
		return nil
	}
	for _, root := range roots {
		if err := walk(root, false); err != nil {
			return nil, err
		}
	}
	if len(points) > 0 && points[len(points)-1].c == ' ' {
		points = points[:len(points)-1]
	}
	var joined strings.Builder
	offsets := make([]int, len(points)+1)
	for i, p := range points {
		if i%128 == 0 && expired() {
			return nil, errSummaryBudget
		}
		offsets[i] = joined.Len()
		joined.WriteRune(p.c)
	}
	text := joined.String()
	offsets[len(points)] = len(text)
	type match struct {
		thread  ThreadQuote
		a, b    *html.Node
		drifted bool
	}
	var matches []match
	for _, t := range threads {
		if expired() {
			return nil, errSummaryBudget
		}
		var selected, everywhere [][2]*html.Node
		// Search UTF-8 directly, then map only actual hits back to DOM points.
		// Advance one rune to retain overlapping matches and bound empty quotes.
		for offset, candidates := 0, 0; offset <= len(text); candidates++ {
			found := strings.Index(text[offset:], t.Exact)
			if found < 0 {
				break
			}
			if expired() || candidates >= 64 {
				return nil, errSummaryBudget
			}
			start := offset + found
			end := start + len(t.Exact)
			if start < end {
				first, ok := slices.BinarySearch(offsets, start)
				last, valid := slices.BinarySearch(offsets, end)
				if !ok || !valid {
					return nil, errSummaryBudget
				}
				span := [2]*html.Node{points[first].node, points[last-1].node}
				everywhere = append(everywhere, span)
				if strings.HasSuffix(text[:start], t.Prefix) && strings.HasPrefix(text[end:], t.Suffix) {
					selected = append(selected, span)
				}
			}
			if start == len(text) {
				break
			}
			_, size := utf8.DecodeRuneInString(text[start:])
			offset = start + size
		}
		if len(selected) == 1 {
			matches = append(matches, match{t, selected[0][0], selected[0][1], false})
		} else if len(selected) == 0 && len(everywhere) == 1 {
			matches = append(matches, match{t, everywhere[0][0], everywhere[0][1], true})
		}
	}
	type block struct{ id, title, tag, heading string }
	var blocks []block
	for _, q := range report.Questions {
		blocks = append(blocks, block{q.ID, q.Title, "tmt-question", "data-question"})
	}
	for _, r := range report.Reviews {
		blocks = append(blocks, block{r.ID, r.Title, "tmt-review", "data-title"})
	}
	for _, r := range report.Readings {
		blocks = append(blocks, block{r.ID, r.Title, "tmt-read", "data-title"})
	}
	for _, b := range blocks {
		var holders []*html.Node
		for i, n := range elements {
			if i%128 == 0 && expired() {
				return nil, errSummaryBudget
			}
			if id, _ := nodeAttr(n, "data-id"); n.Data == b.tag && id == b.id {
				holders = append(holders, n)
			}
		}
		if len(holders) != 1 {
			continue
		}
		element := holders[0]
		var headings []*html.Node
		for c := element.FirstChild; c != nil; c = c.NextSibling {
			if _, ok := nodeAttr(c, b.heading); c.Type == html.ElementNode && ok {
				headings = append(headings, c)
			}
		}
		if len(headings) != 1 {
			continue
		}
		heading := headings[0]
		first := 0
		for first < len(points) && !within(heading, points[first].node) {
			if first%128 == 0 && expired() {
				return nil, errSummaryBudget
			}
			first++
		}
		if first == len(points) {
			continue
		}
		last := first
		for last < len(points) && within(heading, points[last].node) {
			if last%128 == 0 && expired() {
				return nil, errSummaryBudget
			}
			last++
		}
		for first < last && points[first].c == ' ' {
			first++
		}
		for first < last && points[last-1].c == ' ' {
			last--
		}
		if text[offsets[first]:offsets[last]] != b.title {
			continue
		}
		target := heading
		if b.tag == "tmt-question" {
			target = element
		}
		associated := []string{}
		for i, m := range matches {
			if i%128 == 0 && expired() {
				return nil, errSummaryBudget
			}
			if m.drifted && b.tag != "tmt-read" || !within(target, m.a) || !within(target, m.b) {
				continue
			}
			if b.tag != "tmt-question" && m.thread.Exact != b.title {
				continue
			}
			associated = append(associated, m.thread.Key)
		}
		anchors[b.id] = associated
	}
	if expired() {
		return nil, errSummaryBudget
	}
	return anchors, nil
}

// WorkPart is a visible, source-ordered input to the owner's work projection.
// An input's ordinal counts all HTML inputs outside template contents, even
// controls that are ineligible for publication.
type WorkPart struct {
	Heading                     int
	Title, Href, Text, Question string
	Task, Checked               bool
	Input                       int
}

func WorkParts(source string) ([]WorkPart, error) {
	if len(source) > maxSource {
		return nil, ErrSourceTooLarge
	}
	roots, err := fragment(source)
	if err != nil {
		return nil, err
	}
	var parts []WorkPart
	ordinal := 0
	var visit func(*html.Node, bool, bool, bool)
	visit = func(n *html.Node, hidden, control, question bool) {
		if n.Type == html.TextNode {
			if !hidden && strings.Contains(n.Data, "https://github.com/") {
				parts = append(parts, WorkPart{Text: n.Data})
			}
			return
		}
		if n.Type != html.ElementNode || n.Data == "template" {
			return
		}
		hidden = hidden || excludedNode(n)
		control = control || n.Data == "form" || n.Data == "fieldset" || n.Data == "tmt-question" || n.Data == "tmt-questions"
		question = question || n.Data == "tmt-question"
		el := element{node: n, name: n.Data}
		if n.Data == "input" && n.Namespace == "" {
			if !hidden && !control && strings.EqualFold(el.attr("type"), "checkbox") && !el.has("disabled") && !el.has("form") {
				parts = append(parts, WorkPart{Task: true, Input: ordinal, Checked: el.has("checked")})
			}
			ordinal++
		}
		if !hidden {
			switch n.Data {
			case "h2", "h3":
				if !question {
					parts = append(parts, WorkPart{Heading: int(n.Data[1] - '0'), Title: strings.Join(strings.Fields(content(n, "", true)), " ")})
				}
			case "a":
				if href, ok := nodeAttr(n, "href"); ok {
					parts = append(parts, WorkPart{Href: href})
				}
			case "tmt-question", "tmt-questions":
				if el.id() != "" {
					parts = append(parts, WorkPart{Question: el.id()})
				}
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			visit(child, hidden, control, question)
		}
	}
	for _, n := range roots {
		visit(n, false, false, false)
	}
	return parts, nil
}

// Match a whole attribute, consuming any quoted value before looking for
// another name. Reject malformed tags instead of normalizing authored HTML.
var inputAttribute = regexp.MustCompile(`^[\t\n\f\r ]+([^\t\n\f\r =/><"'\x00]+)(?:[\t\n\f\r ]*=[\t\n\f\r ]*(?:"[^"]*"|'[^']*'|[^\t\n\f\r ><"'=\x60\x00]+))?`)

func toggleInput(tag string, checked bool) (string, bool) {
	var out strings.Builder
	out.WriteString(tag[:6])
	if checked {
		out.WriteString(" checked")
	}
	found := false
	for rest := tag[6:]; ; {
		switch strings.TrimLeft(rest, " \t\n\r\f") {
		case ">", "/>":
			out.WriteString(rest)
			return out.String(), found != checked
		}
		match := inputAttribute.FindStringSubmatch(rest)
		if match == nil {
			return "", false
		}
		if strings.EqualFold(match[1], "checked") {
			found = true
		} else {
			out.WriteString(match[0])
		}
		rest = rest[len(match[0]):]
	}
}

// SetCheckbox resolves a DOM ordinal against saved source. Verify the edited
// projection to reject tokenizer/DOM disagreement, including foster parenting.
func SetCheckbox(source string, ordinal int, checked bool) (string, bool) {
	parts, err := WorkParts(source)
	if err != nil {
		return "", false
	}
	heading, eligible := false, false
	for i, p := range parts {
		if p.Heading != 0 {
			heading = true
		}
		if p.Task && p.Input == ordinal && p.Checked != checked && heading {
			eligible = true
			parts[i].Checked = checked
			break
		}
	}
	if !eligible {
		return "", false
	}
	z := html.NewTokenizer(strings.NewReader(source))
	offset, depth, index := 0, 0, 0
	for {
		kind := z.Next()
		if kind == html.ErrorToken {
			return "", false
		}
		start := offset
		offset += len(z.Raw())
		if kind != html.StartTagToken && kind != html.SelfClosingTagToken && kind != html.EndTagToken {
			continue
		}
		name, _ := z.TagName()
		switch string(name) {
		case "noscript":
			z.NextIsNotRawText()
		case "template":
			if kind == html.EndTagToken {
				depth = max(depth-1, 0)
			} else {
				depth++
			}
		case "input":
			if kind == html.EndTagToken || depth > 0 {
				continue
			}
			index++
			if index-1 != ordinal {
				continue
			}
			tag, ok := toggleInput(source[start:offset], checked)
			if !ok {
				return "", false
			}
			edited := source[:start] + tag + source[offset:]
			after, err := WorkParts(edited)
			return edited, err == nil && slices.Equal(parts, after)
		}
	}
}
