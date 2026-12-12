package ops

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// markdownEventName formats one event as the pulldown-cmark fixture does.
func markdownEventName(e mdEvent) string {
	tags := [...]string{mdParagraph: "Paragraph", mdHeading: "Heading", mdBlockQuote: "BlockQuote", mdCodeBlock: "CodeBlock",
		mdHTMLBlock: "HtmlBlock", mdList: "List", mdItem: "Item", mdFootnoteDefinition: "FootnoteDefinition", mdTable: "Table",
		mdTableHead: "TableHead", mdTableRow: "TableRow", mdTableCell: "TableCell", mdEmphasis: "Emphasis", mdStrong: "Strong",
		mdLink: "Link", mdImage: "Image"}
	switch e.kind {
	case mdStart:
		if e.tag == mdLink {
			// The destination decides whether the board opens the link.
			return "+Link(" + e.text + ")"
		}
		return "+" + tags[e.tag]
	case mdEnd:
		return "-" + tags[e.tag]
	case mdText:
		return "text " + strconv.Quote(e.text)
	case mdCode:
		return "code " + strconv.Quote(e.text)
	case mdInlineHTML:
		return "inlinehtml " + strconv.Quote(e.text)
	case mdFootnoteRef:
		return "fnref " + strconv.Quote(e.text)
	case mdSoftBreak:
		return "softbreak"
	case mdHardBreak:
		return "hardbreak"
	}
	return "rule"
}

type rangedName struct {
	name       string
	start, end int
}

var fixtureEvent = regexp.MustCompile(`^(.*) (\d+)\.\.(\d+)$`)

// parseFixtureEvent reads "+Heading1 0..4" as +Heading and its range.
var rustUnicodeEscape = regexp.MustCompile(`\\u\{[0-9a-f]+\}`)

func parseFixtureEvent(text string) rangedName {
	match := fixtureEvent.FindStringSubmatch(text)
	start, _ := strconv.Atoi(match[2])
	end, _ := strconv.Atoi(match[3])
	name := match[1]
	if strings.HasPrefix(name, "+") && !strings.HasPrefix(name, "+Link(") {
		if index := strings.IndexFunc(name[1:], func(r rune) bool { return !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z') }); index >= 0 {
			name = name[:index+1]
		}
	}
	if strings.HasPrefix(name, "text ") {
		// Rust's Debug writes \u{a0}; Go reads \u00a0.
		quoted := rustUnicodeEscape.ReplaceAllStringFunc(name[5:], func(escape string) string {
			value, _ := strconv.ParseUint(escape[3:len(escape)-1], 16, 32)
			return string(rune(value))
		})
		unquoted, err := strconv.Unquote(quoted)
		if err == nil {
			name = "text " + strconv.Quote(unquoted)
		}
	}
	return rangedName{name, start, end}
}

// canonicalMarkdown is what the renderer reads of an event stream: every
// event's start line; a block shown as written by its source, without the
// events inside it; each text with its range, as the renderer wraps it;
// code, inline HTML and footnote references with their exact range.
func canonicalMarkdown(events []rangedName, source string) []string {
	lineOf := func(at int) int { return strings.Count(source[:min(at, len(source))], "\n") }
	raw := []string{"+HtmlBlock", "+FootnoteDefinition", "+Table", "+CodeBlock", "+Image"}
	var out []string
	skip := ""
	for _, e := range events {
		if skip != "" {
			if e.name == "-"+skip {
				out = append(out, e.name)
				skip = ""
			}
			continue
		}
		switch {
		case slices.Contains(raw, e.name):
			out = append(out, fmt.Sprintf("%s L%d %q", e.name, lineOf(e.start), strings.TrimRight(source[e.start:e.end], "\n")))
			if e.name != "+Table" {
				skip = e.name[1:]
			}
		case strings.HasPrefix(e.name, "text "):
			out = append(out, fmt.Sprintf("%s @%d..%d", e.name, e.start, e.end))
		case strings.HasPrefix(e.name, "code "), strings.HasPrefix(e.name, "fnref "), strings.HasPrefix(e.name, "inlinehtml "):
			out = append(out, fmt.Sprintf("%s @%d..%d", e.name, e.start, e.end))
		default:
			out = append(out, fmt.Sprintf("%s L%d", e.name, lineOf(e.start)))
		}
	}
	return out
}

func TestTheMarkdownAdapterReadsWhatPulldownCmarkGivesTheRenderer(t *testing.T) {
	data, err := os.ReadFile("testdata/markdown_pulldown_events.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Cases []struct {
			Source string   `json:"source"`
			Events []string `json:"events"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Cases) < 133 {
		t.Fatal("the corpus is read", len(fixture.Cases))
	}
	for _, c := range fixture.Cases {
		var want, got []rangedName
		for _, e := range c.Events {
			want = append(want, parseFixtureEvent(e))
		}
		for _, e := range markdownEvents(c.Source) {
			got = append(got, rangedName{markdownEventName(e), e.start, e.end})
		}
		if w, g := canonicalMarkdown(want, c.Source), canonicalMarkdown(got, c.Source); !slices.Equal(w, g) {
			t.Errorf("%q:\nwant %q\n got %q", c.Source, w, g)
		}
	}
}
