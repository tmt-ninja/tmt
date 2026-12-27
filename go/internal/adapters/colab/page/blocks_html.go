package page

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// RenderBlocksHTML renders a page of blocks for export: the live blocks in
// order, one deterministic rendering shared byte for byte with the native
// and TypeScript exporters (contracts/vectors/blocks-html-v1.json). Deleted
// blocks and what is under them are left out; siblings come in (pos, id)
// order; adjacent list and to-do items form one nested list. Everything
// authored is escaped; a mockup's markup is written as stored, because a
// batch only stores markup that passed the page check.
func RenderBlocksHTML(raw []byte) ([]byte, error) {
	var blocks any
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return nil, err
	}
	var body strings.Builder
	if all, ok := blocks.(map[string]any); ok {
		renderChildren(&body, all, "root")
	}
	if body.Len() == 0 {
		return []byte{}, nil
	}
	return []byte(blocksStarter + body.String()), nil
}

// The order marks nest in, outermost first. A colour sits inside a link so
// the link does not repaint it; a highlight is outermost so its background
// is one piece.
var blockMarks = [...]string{"highlight", "link", "color", "bold", "italic", "strike", "underline", "code", "agent", "block"}

const blocksDiagramNote = "Open this page in Colab to see the diagram drawn."

// The starter layer's section rhythm, which also marks the page as one that
// uses the design system.
const blocksStarter = "<style>@layer tmt-starter{section{margin:0 0 16px}section>:last-child{margin-bottom:0}section[data-topic]{padding:12px 16px;border:1px solid var(--tmt-ui-surface-rule,#e6e2da);border-radius:12px;background:var(--tmt-ui-surface-topic,#f6f4ef)}h2[data-topic]::before{content:\"Topic\";display:inline-block;margin-inline-end:8px;padding:0 6px;border:1px solid var(--tmt-ui-surface-rule,#e6e2da);border-radius:6px;font-size:13px;font-weight:500;line-height:1.4;vertical-align:middle}li.list-indent-gap{list-style:none}li.todo{list-style-type:\"\\2610  \"}li.done{list-style-type:\"\\2611  \"}}</style>\n"

var htmlEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;")

func escapeHTML(s string) string { return htmlEscaper.Replace(s) }

func field(v any, key string) any {
	m, _ := v.(map[string]any)
	return m[key]
}

func text(v any, key string) (string, bool) {
	s, ok := field(v, key).(string)
	return s, ok
}

func list(v any, key string) []any {
	l, _ := field(v, key).([]any)
	return l
}

// whole is a JSON number that is a non-negative integer.
func whole(v any) (uint64, bool) {
	f, ok := v.(float64)
	if !ok || f < 0 || f != math.Trunc(f) || f > 9_007_199_254_740_991 {
		return 0, false
	}
	return uint64(f), true
}

// rich is the text of a {s, marks} value with its inline marks as tags;
// line feeds become <br>. Offsets count scalar values.
func rich(v any) string {
	s, _ := text(v, "s")
	runes := []rune(s)
	marks := list(v, "marks")
	cuts := []int{0, len(runes)}
	for _, mark := range marks {
		for _, key := range []string{"from", "to"} {
			if at, ok := whole(field(mark, key)); ok {
				cuts = append(cuts, int(min(at, uint64(len(runes)))))
			}
		}
	}
	slices.Sort(cuts)
	cuts = slices.Compact(cuts)
	// covering has the mark of each name over each piece between two cuts. The
	// first in the list wins, so it is set last.
	covering := map[string][]any{}
	for _, mark := range slices.Backward(marks) {
		f, fok := whole(field(mark, "from"))
		t, tok := whole(field(mark, "to"))
		name, _ := text(mark, "mark")
		if !fok || !tok || f >= t || f >= uint64(len(runes)) {
			continue
		}
		if covering[name] == nil {
			covering[name] = make([]any, len(cuts))
		}
		at, _ := slices.BinarySearch(cuts, int(f))
		for ; cuts[at] < int(min(t, uint64(len(runes)))); at++ {
			covering[name][at] = mark
		}
	}
	var out strings.Builder
	for i := 0; i+1 < len(cuts); i++ {
		from, to := cuts[i], cuts[i+1]
		var open, close string
		for _, name := range blockMarks {
			if covering[name] == nil || covering[name][i] == nil {
				continue
			}
			mark := covering[name][i]
			raw, _ := text(mark, "value")
			value := escapeHTML(raw)
			var start, end string
			switch name {
			case "link":
				start, end = `<a href="`+value+`">`, "</a>"
			case "bold":
				start, end = "<strong>", "</strong>"
			case "italic":
				start, end = "<em>", "</em>"
			case "code":
				start, end = "<code>", "</code>"
			case "strike":
				start, end = "<s>", "</s>"
			case "underline":
				start, end = "<u>", "</u>"
			case "color":
				start, end = `<span data-color="`+value+`">`, "</span>"
			case "highlight":
				start, end = `<mark data-highlight="`+value+`">`, "</mark>"
			case "agent":
				start, end = `<span data-agent="`+value+`">`, "</span>"
			default:
				if page, block, ok := strings.Cut(value, "/"); ok {
					start = `<span data-page="` + page + `" data-block="` + block + `">`
				} else {
					start = `<span data-block="` + value + `">`
				}
				end = "</span>"
			}
			open += start
			close = end + close
		}
		out.WriteString(open)
		out.WriteString(strings.ReplaceAll(escapeHTML(string(runes[from:to])), "\n", "<br>"))
		out.WriteString(close)
	}
	return out.String()
}

func plainText(v any) string {
	s, _ := text(v, "s")
	return strings.ReplaceAll(escapeHTML(s), "\n", "<br>")
}

type liveBlock struct {
	id    string
	block any
}

func liveChildren(all map[string]any, parent string) []liveBlock {
	var items []liveBlock
	for id, b := range all {
		m, _ := b.(map[string]any)
		if _, deleted := m["deleted"]; m == nil || m["parent"] != parent || deleted {
			continue
		}
		items = append(items, liveBlock{id, b})
	}
	slices.SortFunc(items, func(a, b liveBlock) int {
		pa, aok := text(a.block, "pos")
		pb, bok := text(b.block, "pos")
		switch {
		case aok != bok:
			if !aok {
				return -1
			}
			return 1
		case pa != pb:
			return strings.Compare(pa, pb)
		}
		return strings.Compare(a.id, b.id)
	})
	return items
}

func isItem(b any) bool {
	t := field(b, "type")
	return t == "list" || t == "todo"
}

func itemHTML(b any) string {
	props := field(b, "props")
	if field(b, "type") != "todo" {
		return rich(field(b, "text"))
	}
	var note []string
	if who, ok := text(props, "assignee"); ok {
		note = append(note, escapeHTML(who))
	}
	if due, ok := text(props, "due"); ok {
		note = append(note, "due "+escapeHTML(due))
	}
	suffix := ""
	if len(note) > 0 {
		suffix = " (" + strings.Join(note, ", ") + ")"
	}
	return rich(field(b, "text")) + suffix
}

func startList(tag string, depth int) string {
	switch {
	case tag == "ol" && depth == 0:
		return "<ol>"
	case tag == "ol" && depth == 1:
		return `<ol type="a">`
	case tag == "ol":
		return `<ol type="i">`
	case depth == 0:
		return "<ul>"
	case depth == 1:
		return `<ul type="circle">`
	}
	return `<ul type="square">`
}

// listRun writes adjacent items as nested ul/ol. A jump in depth gets
// markerless intermediate parents.
func listRun(out *strings.Builder, run []liveBlock) {
	var open []string
	for _, item := range run {
		props := field(item.block, "props")
		indent, _ := whole(field(props, "indent"))
		depth := int(min(indent, 2))
		tag := "ul"
		if field(item.block, "type") == "list" && field(props, "style") == "number" {
			tag = "ol"
		}
		for len(open) > depth+1 {
			out.WriteString("</li></" + open[len(open)-1] + ">")
			open = open[:len(open)-1]
		}
		if len(open) == depth+1 {
			if open[depth] == tag {
				out.WriteString("</li>")
			} else {
				out.WriteString("</li></" + open[depth] + ">")
				out.WriteString(startList(tag, depth))
				open[depth] = tag
			}
		}
		carried := len(open)
		for len(open) < depth+1 {
			if len(open) > 0 && len(open) > carried {
				out.WriteString(`<li class="list-indent-gap" role="presentation">`)
			}
			level := len(open)
			kind := "ul"
			if level == depth {
				kind = tag
			}
			out.WriteString(startList(kind, level))
			open = append(open, kind)
		}
		switch {
		case field(item.block, "type") == "todo" && field(props, "checked") == true:
			out.WriteString(`<li class="todo done">`)
		case field(item.block, "type") == "todo":
			out.WriteString(`<li class="todo">`)
		default:
			out.WriteString("<li>")
		}
		out.WriteString(itemHTML(item.block))
	}
	for len(open) > 0 {
		out.WriteString("</li></" + open[len(open)-1] + ">")
		open = open[:len(open)-1]
	}
	out.WriteString("\n")
}

func sectionLabel(out *strings.Builder, label string) {
	out.WriteString(`<h2 class="tmt-ui-section-heading" data-variant="label">` + label + "</h2>")
}

func renderTable(out *strings.Builder, all map[string]any, id string, b any) {
	props := field(b, "props")
	columns := list(props, "columns")
	out.WriteString(`<section class="tmt-ui-section">`)
	if label, ok := text(props, "label"); ok {
		sectionLabel(out, escapeHTML(label))
	}
	out.WriteString("<table>")
	if field(props, "header") != false && len(columns) > 0 {
		out.WriteString("<thead><tr>")
		for _, column := range columns {
			name, _ := text(column, "name")
			out.WriteString("<th>" + escapeHTML(name) + "</th>")
		}
		out.WriteString("</tr></thead>")
	}
	out.WriteString("<tbody>")
	for _, row := range liveChildren(all, id) {
		out.WriteString("<tr>")
		for _, column := range columns {
			cell := ""
			if column, ok := text(column, "id"); ok {
				if value := field(field(row.block, "cells"), column); value != nil {
					cell = rich(value)
				}
			}
			out.WriteString("<td>" + cell + "</td>")
		}
		out.WriteString("</tr>")
	}
	out.WriteString("</tbody></table></section>\n")
}

func optionalEscaped(v any, key string) (string, bool) {
	s, ok := text(v, key)
	return escapeHTML(s), ok
}

func renderBlock(out *strings.Builder, all map[string]any, id string, b any) {
	props := field(b, "props")
	kind, _ := text(b, "type")
	switch kind {
	case "paragraph":
		out.WriteString("<p>" + rich(field(b, "text")) + "</p>\n")
	case "quote":
		out.WriteString("<blockquote>" + rich(field(b, "text")) + "</blockquote>\n")
	case "divider":
		out.WriteString("<hr>\n")
	case "heading":
		level, topic := "2", ""
		if field(props, "level") == float64(3) {
			level = "3"
		} else if field(props, "topic") == true {
			topic = " data-topic"
		}
		out.WriteString("<h" + level + topic + ">" + rich(field(b, "text")) + "</h" + level + ">\n")
	case "topic":
		title := rich(field(b, "text"))
		if field(props, "archived") != nil {
			code, stored := optionalEscaped(props, "code")
			if !stored { // the one the page shows
				code = colabschema.TopicCodes(all)[id]
			}
			out.WriteString("<p data-topic-archived>" + title + " <code>" + code + "</code> (archived)</p>\n")
			return
		}
		out.WriteString("<section data-topic>\n<h2 data-topic>" + title + "</h2>\n")
		renderChildren(out, all, id)
		out.WriteString("</section>\n")
	case "table":
		renderTable(out, all, id, b)
	case "card":
		title, hasTitle := optionalEscaped(props, "title")
		meta, hasMeta := optionalEscaped(props, "meta")
		switch {
		case field(props, "collapsible") == true:
			open := " open"
			if field(props, "collapsed") == true {
				open = ""
			}
			out.WriteString(`<details class="tmt-ui-disclosure"` + open + "><summary>" + title + "</summary>")
			if hasMeta {
				out.WriteString("<p><small>" + meta + "</small></p>")
			}
			out.WriteString("\n")
			renderChildren(out, all, id)
			out.WriteString("</details>\n")
		case field(props, "variant") == "section":
			out.WriteString(`<section class="tmt-ui-section">`)
			if hasTitle {
				sectionLabel(out, title)
			}
			out.WriteString("\n")
			renderChildren(out, all, id)
			out.WriteString("</section>\n")
		default:
			out.WriteString(`<section class="tmt-ui-section"><div class="tmt-ui-card">`)
			if hasTitle || hasMeta {
				out.WriteString(`<div class="tmt-ui-card-head">`)
				if hasTitle {
					out.WriteString(`<h3 class="tmt-ui-card-title">` + title + "</h3>")
				}
				if hasMeta {
					out.WriteString(`<span class="tmt-ui-card-meta">` + meta + "</span>")
				}
				out.WriteString("</div>")
			}
			out.WriteString("\n")
			renderChildren(out, all, id)
			out.WriteString("</div></section>\n")
		}
	case "question":
		choices := list(props, "choices")
		qkind, ok := text(props, "kind")
		if !ok {
			qkind = "single"
			if len(choices) == 0 {
				qkind = "short"
			}
		}
		out.WriteString(`<tmt-question data-id="` + escapeHTML(id) + `" data-kind="` + escapeHTML(qkind) + `"`)
		out.WriteString("><p data-question>" + plainText(field(b, "text")) + "</p>")
		if d, ok := text(props, "description"); ok && strings.TrimSpace(d) != "" {
			out.WriteString("<p data-question-description>" + escapeHTML(d) + "</p>")
		}
		for _, choice := range choices {
			s, _ := choice.(string)
			out.WriteString("<span data-choice>" + escapeHTML(s) + "</span>")
		}
		out.WriteString("</tmt-question>\n")
	case "callout":
		out.WriteString(`<div class="tmt-ui-notice" data-tinted`)
		if tone, ok := optionalEscaped(props, "tone"); ok {
			out.WriteString(` data-tone="` + tone + `"`)
		}
		out.WriteString(">")
		if label, ok := optionalEscaped(props, "label"); ok {
			out.WriteString(`<div class="tmt-ui-notice-eyebrow">` + label + "</div>")
		}
		if heading, ok := optionalEscaped(props, "heading"); ok {
			out.WriteString(`<h3 class="tmt-ui-notice-heading">` + heading + "</h3>")
		}
		out.WriteString(`<div class="tmt-ui-notice-body">` + rich(field(b, "text")) + "</div></div>\n")
	case "code":
		out.WriteString("<pre")
		if name, ok := optionalEscaped(props, "filename"); ok {
			out.WriteString(` data-filename="` + name + `"`)
		}
		out.WriteString("><code")
		if language, ok := optionalEscaped(props, "language"); ok {
			out.WriteString(` class="language-` + language + `"`)
		}
		body, _ := text(field(b, "text"), "s")
		out.WriteString(">" + escapeHTML(body) + "</code></pre>\n")
	case "image":
		if field(props, "variant") == "file" {
			out.WriteString("<ul>")
			for _, file := range list(props, "files") {
				name, _ := optionalEscaped(file, "name")
				label := name
				if href, ok := optionalEscaped(file, "href"); ok {
					label = `<a href="` + href + `">` + name + "</a>"
				}
				out.WriteString("<li>" + label + "</li>")
			}
			out.WriteString("</ul>\n")
			return
		}
		for _, image := range list(props, "images") {
			src, _ := optionalEscaped(image, "src")
			out.WriteString(`<figure><img src="` + src + `"`)
			if alt, ok := optionalEscaped(image, "alt"); ok {
				out.WriteString(` alt="` + alt + `"`)
			}
			out.WriteString(">")
			if caption, ok := optionalEscaped(image, "caption"); ok {
				out.WriteString("<figcaption>" + caption + "</figcaption>")
			}
			out.WriteString("</figure>\n")
		}
	case "mockup":
		if screens := list(props, "screens"); len(screens) > 0 {
			for _, screen := range screens {
				out.WriteString("<div data-mockup")
				if label, ok := optionalEscaped(screen, "label"); ok {
					out.WriteString(` data-label="` + label + `"`)
				}
				markup, _ := text(screen, "markup")
				out.WriteString(">" + markup + "</div>\n")
			}
			return
		}
		markup, _ := text(props, "markup")
		out.WriteString("<div data-mockup>" + markup + "</div>\n")
	case "work-bundle":
		page, _ := optionalEscaped(props, "page")
		out.WriteString(`<div data-work-bundle="` + page + `"`)
		if n, ok := whole(field(props, "number")); ok {
			out.WriteString(` data-number="` + strconv.FormatUint(n, 10) + `"`)
		}
		out.WriteString(">")
		if work, ok := optionalEscaped(props, "work"); ok {
			out.WriteString("<p>" + work + "</p>")
		}
		if tickets := list(props, "tickets"); len(tickets) > 0 {
			out.WriteString("<ul>")
			for _, ticket := range tickets {
				href, _ := optionalEscaped(ticket, "href")
				label, _ := optionalEscaped(ticket, "label")
				out.WriteString(`<li><a href="` + href + `">` + label + "</a></li>")
			}
			out.WriteString("</ul>")
		}
		out.WriteString("</div>\n")
	case "page-view":
		out.WriteString(`<section class="tmt-ui-section" data-page-view>`)
		if label, ok := optionalEscaped(props, "label"); ok {
			sectionLabel(out, label)
		}
		if rows := list(props, "rows"); len(rows) > 0 {
			out.WriteString("<ul>")
			for _, row := range rows {
				name, _ := optionalEscaped(row, "name")
				out.WriteString("<li>" + name + "</li>")
			}
			out.WriteString("</ul>")
		}
		out.WriteString("</section>\n")
	case "chart":
		renderChart(out, props)
	case "diagram":
		out.WriteString("<figure data-diagram>")
		if title, ok := optionalEscaped(props, "title"); ok {
			out.WriteString("<figcaption>" + title + "</figcaption>")
		}
		body, _ := text(field(b, "text"), "s")
		out.WriteString(`<pre><code class="language-mermaid">` + escapeHTML(body) + "</code></pre><p>" + blocksDiagramNote + "</p></figure>\n")
	}
}

// shown is a stored whole number with decimals places, exactly.
func shown(value uint64, decimals int) string {
	if decimals == 0 {
		return strconv.FormatUint(value, 10)
	}
	unit := uint64(math.Pow10(decimals))
	return fmt.Sprintf("%d.%0*d", value/unit, decimals, value%unit)
}

// renderChart exports a chart as its data, one row per series.
func renderChart(out *strings.Builder, props any) {
	d, _ := whole(field(props, "decimals"))
	decimals := int(min(d, 3))
	kind, _ := optionalEscaped(props, "kind")
	title, _ := optionalEscaped(props, "title")
	out.WriteString(`<figure data-chart="` + kind + `"><figcaption>` + title + "</figcaption><table><thead><tr><th></th>")
	for _, category := range list(props, "categories") {
		s, _ := category.(string)
		out.WriteString("<th>" + escapeHTML(s) + "</th>")
	}
	out.WriteString("</tr></thead><tbody>")
	for _, series := range list(props, "series") {
		name, _ := optionalEscaped(series, "name")
		out.WriteString("<tr><th>" + name + "</th>")
		for _, value := range list(series, "values") {
			if n, ok := whole(value); ok {
				out.WriteString("<td>" + shown(n, decimals) + "</td>")
			} else {
				out.WriteString("<td>—</td>")
			}
		}
		out.WriteString("</tr>")
	}
	out.WriteString("</tbody></table></figure>\n")
}

// h2 reports a level 2 heading and whether it is a topic.
func h2(b any) (topic, ok bool) {
	props := field(b, "props")
	if field(b, "type") != "heading" || field(props, "level") == float64(3) {
		return false, false
	}
	return field(props, "topic") == true, true
}

func renderChildren(out *strings.Builder, all map[string]any, parent string) {
	items := liveChildren(all, parent)
	// On the page's own level, a heading marked as a topic and everything up to the next H2 or
	// topic block is one section.
	topic := false
	for at := 0; at < len(items); {
		if topic && field(items[at].block, "type") == "topic" {
			out.WriteString("</section>\n")
			topic = false
		}
		if marked, ok := h2(items[at].block); ok && parent == "root" {
			if topic {
				out.WriteString("</section>\n")
			}
			if marked {
				out.WriteString("<section data-topic>\n")
			}
			topic = marked
		}
		if isItem(items[at].block) {
			end := at
			for end < len(items) && isItem(items[end].block) {
				end++
			}
			listRun(out, items[at:end])
			at = end
		} else {
			renderBlock(out, all, items[at].id, items[at].block)
			at++
		}
	}
	if topic {
		out.WriteString("</section>\n")
	}
}
