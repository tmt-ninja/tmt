package pagecheck

import (
	"errors"
	"slices"
	"strings"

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
			for _, c := range n.Data {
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
	text := make([]rune, len(points))
	for i, p := range points {
		text[i] = p.c
	}
	hasAt := func(at int, s []rune) bool {
		return at >= 0 && at+len(s) <= len(text) && slices.Equal(text[at:at+len(s)], s)
	}
	type match struct {
		thread  ThreadQuote
		a, b    *html.Node
		drifted bool
	}
	var matches []match
	for _, t := range threads {
		exact, prefix, suffix := []rune(t.Exact), []rune(t.Prefix), []rune(t.Suffix)
		var selected, everywhere [][2]*html.Node
		candidates := 0
		for start := 0; start <= len(text); start++ {
			if !hasAt(start, exact) {
				continue
			}
			if candidates++; candidates > 64 {
				return nil, errSummaryBudget
			}
			if len(exact) == 0 {
				continue
			}
			span := [2]*html.Node{points[start].node, points[start+len(exact)-1].node}
			everywhere = append(everywhere, span)
			if hasAt(start-len(prefix), prefix) && hasAt(start+len(exact), suffix) {
				selected = append(selected, span)
			}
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
		for _, n := range elements {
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
		first := slices.IndexFunc(points, func(p point) bool { return within(heading, p.node) })
		if first < 0 {
			continue
		}
		last := first
		for last < len(points) && within(heading, points[last].node) {
			last++
		}
		for first < last && points[first].c == ' ' {
			first++
		}
		for first < last && points[last-1].c == ' ' {
			last--
		}
		if string(text[first:last]) != b.title {
			continue
		}
		target := heading
		if b.tag == "tmt-question" {
			target = element
		}
		associated := []string{}
		for _, m := range matches {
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
	return anchors, nil
}
