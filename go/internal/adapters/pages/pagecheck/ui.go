package pagecheck

import (
	"slices"
	"strings"
)

func (r *Report) ui(nodes []*element) {
	for _, n := range nodes {
		for _, class := range classes(n.attr("class")) {
			if strings.HasPrefix(class, "tmt-ui-") && !slices.Contains(catalog.Classes, class) {
				r.add(n, "warning", "unknown-ui-class")
				break
			}
		}
		if n.name == "tmt-icon" && !slices.Contains(catalog.Icons, n.attr("name")) {
			r.add(n, "warning", "unknown-icon")
		}
	}
	r.design(nodes)
}

func UsesDesign(source string) bool {
	lower := asciiLower(source)
	return strings.Contains(lower, "tmt-ui-") || strings.Contains(lower, "<tmt-icon") || strings.Contains(lower, "tmt-starter")
}

func (r *Report) hints(source string, nodes []*element) {
	styled, asks := false, false
	for _, n := range nodes {
		styled = styled || n.name == "style" || n.has("style")
		if asks || n.name != "p" && n.name != "li" || n.closest(questionTag, groupTag, "blockquote", "pre", "code", "template") != nil {
			continue
		}
		hidden := false
		for a := n; a != nil; a = a.parent {
			if a.excluded() {
				hidden = true
				break
			}
		}
		if !hidden {
			text := strings.TrimSpace(content(n.node, "", true))
			asks = strings.HasSuffix(text, "?") || strings.HasSuffix(text, "？")
		}
	}
	if styled && !UsesDesign(source) {
		lower := asciiLower(source)
		if !strings.Contains(lower, "--ink:") || !strings.Contains(lower, "--paper:") {
			r.Hints = append(r.Hints, "own-style-only")
		}
	}
	if asks {
		r.Hints = append(r.Hints, "prose-question")
	}
}

// Native marker and directive comparisons fold only ASCII letters.
func asciiLower(s string) string {
	return strings.Map(func(c rune) rune {
		if c >= 'A' && c <= 'Z' {
			return c + 'a' - 'A'
		}
		return c
	}, s)
}

// RuntimeMarkers reads the first marker in document order, ignoring inert templates.
func RuntimeMarkers(source string) (react, pinned, ok bool) {
	nodes, deep, err := parse(source)
	if err != nil || deep != nil {
		return false, false, false
	}
	seen := false
	for _, n := range nodes {
		if n.name != "meta" {
			continue
		}
		switch n.attr("name") {
		case "tmt-ds":
			pinned = true
		case "tmt-colab-runtime":
			if !seen {
				react = slices.Contains(classes(n.attr("content")), "react")
				seen = true
			}
		}
	}
	return react, pinned, true
}
