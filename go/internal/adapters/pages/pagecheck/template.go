package pagecheck

import (
	"errors"
	"strings"

	"golang.org/x/net/html"
)

var attributeEscape = strings.NewReplacer("&", "&amp;", "\"", "&quot;", "<", "&lt;", ">", "&gt;")

func EscapeTemplateAgent(name string) string { return attributeEscape.Replace(name) }

// RewriteTemplateAgents keeps the author's exact bytes outside the routing
// attributes. Token offsets skip comments, scripts and unfinished tags.
func RewriteTemplateAgents(source, creator string) (string, error) {
	invalid := errors.New("COLAB_TEMPLATE_UNREADABLE")
	before, err := Check(source)
	if err != nil {
		return "", invalid
	}
	var out strings.Builder
	z := html.NewTokenizer(strings.NewReader(source))
	pos, last, tags := 0, 0, 0
	escaped := EscapeTemplateAgent(creator)
	for {
		kind := z.Next()
		if kind == html.ErrorToken {
			break
		}
		start := pos
		pos += len(z.Raw())
		if kind != html.StartTagToken && kind != html.SelfClosingTagToken {
			continue
		}
		name, _ := z.TagName()
		switch string(name) {
		case "noscript":
			z.NextIsNotRawText()
		case "tmt-question", "tmt-review", "tmt-read":
			tags++
			out.WriteString(source[last:start])
			out.WriteString(rewriteAgentTag(source[start:pos], 1+len(name), escaped))
			last = pos
		}
	}
	out.WriteString(source[last:])
	result := out.String()
	after, err := Check(result)
	if err != nil || len(before.QuestionSources) != len(after.QuestionSources) || len(after.QuestionSources)+len(after.Reviews)+len(after.Readings) > tags {
		return "", invalid
	}
	for i, q := range after.QuestionSources {
		if q.ID != before.QuestionSources[i].ID || q.Agent != creator {
			return "", invalid
		}
	}
	for _, r := range after.Reviews {
		if r.Agent != creator {
			return "", invalid
		}
	}
	for _, r := range after.Readings {
		if r.Agent != creator {
			return "", invalid
		}
	}
	return result, nil
}

// Change only the first data-agent, as in HTML attribute resolution.
func rewriteAgentTag(tag string, end int, value string) string {
	const space = " \t\r\n\v\f"
	blank := func(i int) bool { return i < len(tag) && strings.IndexByte(space, tag[i]) >= 0 }
	for i := end; i < len(tag); {
		ws := i
		for blank(i) || i < len(tag) && tag[i] == '/' {
			i++
		}
		if i >= len(tag) || tag[i] == '>' {
			break
		}
		start := i
		for i < len(tag) && !blank(i) && !strings.ContainsRune("=/>", rune(tag[i])) {
			i++
		}
		keyEnd := i
		for blank(i) {
			i++
		}
		val := -1
		if i < len(tag) && tag[i] == '=' {
			i++
			for blank(i) {
				i++
			}
			val = i
			if i < len(tag) && (tag[i] == '"' || tag[i] == '\'') {
				n := strings.IndexByte(tag[i+1:], tag[i])
				if n < 0 {
					return tag
				}
				i += n + 2
			} else {
				for i < len(tag) && !blank(i) && tag[i] != '>' {
					i++
				}
			}
		} else {
			i = keyEnd
		}
		if !strings.EqualFold(tag[start:keyEnd], "data-agent") {
			continue
		}
		if value == "" {
			return tag[:ws] + tag[i:]
		}
		if val < 0 {
			return tag[:keyEnd] + `="` + value + `"` + tag[keyEnd:]
		}
		return tag[:val] + `"` + value + `"` + tag[i:]
	}
	if value == "" {
		return tag
	}
	return tag[:end] + ` data-agent="` + value + `"` + tag[end:]
}
