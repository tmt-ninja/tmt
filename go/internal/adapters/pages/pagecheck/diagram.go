package pagecheck

import (
	"regexp"
	"slices"
	"strings"
)

var mermaidClass = regexp.MustCompile(`:::[a-zA-Z0-9_-]+`)

// diagram applies the browser drawability limits before Mermaid parses the text.
func diagram(source string) (code string, line, limit int) {
	const size = 16 << 10
	if len(source) > size {
		return "diagram-size", 1 + strings.Count(source[:size], "\n"), size
	}
	if i := strings.Index(source, "%%{"); i >= 0 {
		return "diagram-directive", 1 + strings.Count(source[:i], "\n"), 0
	}
	var strip []string
	var sequence, exact bool
	drawn := 0
	for i, s := range strings.Split(source, "\n") {
		s = strings.TrimLeftFunc(s, jsSpace)
		if s == "" || strings.HasPrefix(s, "%%") {
			continue
		}
		word := s
		space := strings.IndexFunc(s, jsSpace)
		if space >= 0 {
			word = s[:space]
		}
		if limit == 0 {
			switch word {
			case "flowchart", "graph":
				return "", 0, 0
			case "sequenceDiagram":
				sequence = true
				limit = 400
				strip = []string{"link", "links", "properties", "details"}
			case "stateDiagram", "stateDiagram-v2":
				limit = 300
				strip = []string{"classdef", "class", "style", "click"}
			case "gantt":
				limit = 400
				strip = []string{"click", "tickinterval", "todaymarker", "excludes"}
			case "classDiagram", "classDiagram-v2":
				exact = true
				limit = 300
				strip = []string{"style", "classDef", "cssClass", "click", "link", "callback"}
			default:
				return "diagram-kind", i + 1, 0
			}
		}
		if !exact {
			word = asciiLower(word)
		}
		if space >= 0 && slices.Contains(strip, word) {
			continue
		}
		if !sequence && strings.Contains(s, ":::") {
			s = strings.TrimFunc(mermaidClass.ReplaceAllString(s, ""), jsSpace)
			if s == "" || strings.HasPrefix(s, "%%") {
				continue
			}
		}
		drawn++
		if drawn > limit {
			return "diagram-lines", i + 1, limit
		}
	}
	if limit == 0 {
		return "diagram-empty", 1, 0
	}
	return "", 0, 0
}
