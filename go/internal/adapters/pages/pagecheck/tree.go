package pagecheck

import (
	"bytes"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

type element struct {
	node          *html.Node
	name          string
	line, ordinal int
	parent        *element
	children      []*element
}

func (n *element) is(name string) bool { return n != nil && n.name == name }

func (n *element) optional(key string) *string {
	for i := range n.node.Attr {
		if n.node.Attr[i].Key == key {
			return &n.node.Attr[i].Val
		}
	}
	return nil
}

func (n *element) attrCount() int { return len(n.node.Attr) }

func (n *element) attr(key string) string {
	if a := n.optional(key); a != nil {
		return *a
	}
	return ""
}

func (n *element) id() string { return n.attr("data-id") }

func (n *element) has(key string) bool { return n.optional(key) != nil }

func (n *element) class(name string) bool { return slices.Contains(classes(n.attr("class")), name) }

func classes(value string) []string {
	return strings.FieldsFunc(value, func(r rune) bool { return r == ' ' || r == '\t' || r == '\r' || r == '\n' || r == '\f' })
}

func (n *element) closest(tags ...string) *element {
	for a := n.parent; a != nil; a = a.parent {
		if slices.Contains(tags, a.name) {
			return a
		}
	}
	return nil
}

func (n *element) marked(key string) []*element {
	var found []*element
	for _, c := range n.children {
		if c.has(key) {
			found = append(found, c)
		}
	}
	return found
}

func (n *element) plain() bool {
	for c := n.node.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.TextNode {
			return false
		}
	}
	return true
}

func (n *element) excluded() bool {
	switch n.name {
	case "head", "script", "style", "template", "noscript", "tmt-thread-ref":
		return true
	}
	return n.has("hidden") || n.has("data-colab-highlight") || n.has("data-colab-image")
}

func (n *element) text(except string) string { return content(n.node, except, false) }

func content(root *html.Node, except string, visible bool) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(p *html.Node) {
		for c := p.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.TextNode {
				b.WriteString(c.Data)
				continue
			}
			if c.Type != html.ElementNode || c.DataAtom == atom.Template {
				continue
			}
			n := element{node: c, name: c.Data}
			if visible && n.excluded() || p == root && except != "" && n.has(except) {
				continue
			}
			walk(c)
		}
	}
	walk(root)
	return b.String()
}

// Foster parenting can move a tag ahead of earlier siblings of the same
// type. Match the decoded attributes, then consume identical tags in order.
func sourceKey(tag string, attrs []html.Attribute) string {
	if len(attrs) == 0 {
		return tag
	}
	var b strings.Builder
	b.WriteString(tag)
	for _, a := range attrs {
		b.WriteByte(0)
		b.WriteString(a.Key)
		b.WriteByte(0)
		b.WriteString(strconv.Itoa(len(a.Val)))
		b.WriteByte(':')
		b.WriteString(a.Val)
	}
	return b.String()
}

// The fragment parser owns HTML structure. The tokenizer supplies the line
// at the end of each authored start tag, including multiline attributes.
func sourceLines(source string) map[string][]int {
	lines := map[string][]int{}
	z := html.NewTokenizer(strings.NewReader(source))
	line := 1
	for {
		typ := z.Next()
		line += bytes.Count(z.Raw(), []byte{'\n'})
		switch typ {
		case html.ErrorToken:
			return lines
		case html.StartTagToken, html.SelfClosingTagToken:
			tok := z.Token()
			tag := sourceKey(tok.Data, tok.Attr)
			if tok.Data == "noscript" {
				z.NextIsNotRawText()
			}
			lines[tag] = append(lines[tag], line)
		}
	}
}

func fragment(source string) ([]*html.Node, error) {
	context := &html.Node{Type: html.ElementNode, DataAtom: atom.Template, Data: "template"}
	return html.ParseFragmentWithOptions(strings.NewReader(source), context, html.ParseOptionEnableScripting(false))
}

func parse(source string) ([]*element, *element, error) {
	roots, err := fragment(source)
	if err != nil {
		return depthBoundary(source, err)
	}
	return collect(source, roots)
}

func collect(source string, roots []*html.Node) ([]*element, *element, error) {
	lines := sourceLines(source)
	counts := map[string]int{}
	var nodes []*element
	var walk func(*html.Node, *element, int, bool) *element
	walk = func(raw *html.Node, parent *element, depth int, inert bool) *element {
		if raw.Type != html.ElementNode {
			return nil
		}
		tag := raw.Data
		line := 1
		key := sourceKey(tag, raw.Attr)
		if queue := lines[key]; len(queue) > 0 {
			line = queue[0]
			lines[key] = queue[1:]
		}
		var n *element
		if !inert {
			counts[tag]++
			n = &element{node: raw, parent: parent, name: tag, ordinal: counts[tag], line: line}
			if depth > maxDepth {
				return n
			}
			if parent != nil {
				parent.children = append(parent.children, n)
			}
			nodes = append(nodes, n)
		}
		for c := raw.FirstChild; c != nil; c = c.NextSibling {
			if deep := walk(c, n, depth+1, inert || raw.DataAtom == atom.Template); deep != nil {
				return deep
			}
		}
		return nil
	}
	for _, root := range roots {
		if deep := walk(root, nil, 1, false); deep != nil {
			return nil, deep, nil
		}
	}
	return nodes, nil, nil
}

// x/net counts its synthetic fragment root in the 512 open elements.
// At the boundary parse inside the outer container so that the final
// authored element still fits. Never return a partial verdict on overflow.
func depthBoundary(source string, parseErr error) ([]*element, *element, error) {
	if !strings.Contains(parseErr.Error(), "open stack of elements exceeds") {
		return nil, nil, parseErr
	}
	z := html.NewTokenizer(strings.NewReader(source))
	var stack []string
	counts := map[string]int{}
	line, offset := 1, 0
	var outer *html.Node
	var roots []*html.Node
	var from, open, start int
	var boundary bool
	finish := func(end int) error {
		before, err := fragment(source[from:open])
		if err != nil {
			return err
		}
		children, err := html.ParseFragmentWithOptions(strings.NewReader(source[start:end]), outer, html.ParseOptionEnableScripting(false))
		if err != nil {
			return err
		}
		for _, child := range children {
			outer.AppendChild(child)
		}
		roots = append(roots, before...)
		roots = append(roots, outer)
		from = offset
		return nil
	}
	for {
		typ := z.Next()
		raw := z.Raw()
		line += bytes.Count(raw, []byte{'\n'})
		offset += len(raw)
		if typ == html.ErrorToken {
			break
		}
		if typ != html.StartTagToken && typ != html.SelfClosingTagToken && typ != html.EndTagToken {
			continue
		}
		tok := z.Token()
		if typ == html.EndTagToken {
			for i := len(stack) - 1; i >= 0; i-- {
				if stack[i] == tok.Data {
					stack = stack[:i]
					if i == 0 && boundary {
						if err := finish(offset - len(raw)); err != nil {
							return nil, nil, err
						}
						boundary = false
					}
					break
				}
			}
			continue
		}
		counts[tok.Data]++
		if len(stack) >= maxDepth {
			return nil, &element{node: &html.Node{Attr: tok.Attr}, name: tok.Data, ordinal: counts[tok.Data], line: line}, nil
		}
		switch tok.Data {
		case "area", "base", "br", "col", "embed", "hr", "img", "input", "link", "meta", "param", "source", "track", "wbr":
			continue
		case "noscript":
			z.NextIsNotRawText()
		}
		if len(stack) == 0 {
			outer = &html.Node{Type: html.ElementNode, Data: tok.Data, DataAtom: tok.DataAtom, Attr: tok.Attr}
			open, start = offset-len(raw), offset
		}
		stack = append(stack, tok.Data)
		if len(stack) == maxDepth {
			boundary = true
		}
	}
	if boundary {
		if err := finish(len(source)); err != nil {
			return nil, nil, err
		}
	}
	if len(roots) == 0 {
		return nil, nil, parseErr
	}
	rest, err := fragment(source[from:])
	if err != nil {
		return nil, nil, err
	}
	return collect(source, append(roots, rest...))
}
