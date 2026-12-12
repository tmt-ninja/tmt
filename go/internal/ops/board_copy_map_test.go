package ops

import (
	"strings"
	"testing"
)

func copyTestMap(messages []string, lines []*copyAt) *copyMap {
	m := &copyMap{messages: messages}
	for _, at := range lines {
		m.rows = append(m.rows, newCopyRow(at, "", nil))
	}
	return m
}

func copyLine(message, line int) *copyAt { return &copyAt{message, line} }

func shownCopyMap(messages []string, lines []*copyAt, rows []string) *copyMap {
	m := copyTestMap(messages, lines)
	for index := range m.rows {
		m.rows[index].shown = rows[index]
	}
	return m
}

func copyAll(m *copyMap, shown []string, first, last int) string {
	return copyPassage(m, copySelected{first: first, last: last, shown: shown})
}

func copyCutAt(m *copyMap, first, last, start, end int) string {
	shown := make([]string, last-first+1)
	return copyPassage(m, copySelected{first: first, last: last, shown: shown,
		start: copyEnd{row: m.rows[first].shown, at: start}, end: copyEnd{row: m.rows[last].shown, at: end}})
}

func renderedCopyMap(source string, width int) *copyMap {
	mapped := renderConversation(source, width, boardLooks()[0].look, nil, nil)
	m := &copyMap{messages: []string{source}}
	codes := mapped.codeOrigins
	for index, line := range mapped.lines {
		var where *copyAt
		if line.Width() > 0 {
			where = copyLine(0, mapped.sources[index])
		}
		row := newCopyRow(where, lineText(line), mapped.mentions[index])
		if len(codes) > 0 && codes[0].row == index {
			origin := codes[0].origin
			row.codeOrigin = &origin
			codes = codes[1:]
		}
		m.rows = append(m.rows, row)
	}
	return m
}

func findShown(t *testing.T, m *copyMap, text string) (int, int, int) {
	for index, row := range m.rows {
		if at := strings.Index(row.shown, text); at >= 0 {
			return index, at, at + len(text)
		}
	}
	t.Fatalf("%q is displayed", text)
	return 0, 0, 0
}

func TestCopyingKeepsTheMarkdownOfWholeLinesAndTheExactCharactersInside(t *testing.T) {
	if got := copyAll(copyTestMap([]string{"a long paragraph that wraps\nnext line"}, []*copyAt{copyLine(0, 0), copyLine(0, 0), copyLine(0, 1)}),
		[]string{"a long paragraph", "that wraps", "next line"}, 0, 2); got != "a long paragraph that wraps\nnext line" {
		t.Fatalf("wrapped: %q", got)
	}
	table := "| a | b |\n|---|---|\n| 1 | 2 |\n| 3 | 4 |"
	tableMap := copyTestMap([]string{table}, []*copyAt{copyLine(0, 0), copyLine(0, 0), copyLine(0, 0), copyLine(0, 2), copyLine(0, 3), copyLine(0, 3)})
	tableRows := []string{"┌─┐", "│ a │ b │", "├─┤", "│ 1 │ 2 │", "│ 3 │ 4 │", "└─┘"}
	if got := copyAll(tableMap, tableRows, 0, 5); got != table {
		t.Fatalf("table: %q", got)
	}
	if got := copyAll(tableMap, tableRows[4:5], 4, 4); got != "| a | b |\n|---|---|\n| 3 | 4 |" {
		t.Fatalf("table row: %q", got)
	}
	code := "```rust\nlet a = 1;\nlet b = 2;\nlet c = 3;\n```"
	codeMap := copyTestMap([]string{code}, []*copyAt{copyLine(0, 1), copyLine(0, 2), copyLine(0, 3)})
	if got := copyAll(codeMap, []string{"let b = 2;"}, 1, 1); got != "```rust\nlet b = 2;\n```" {
		t.Fatalf("code: %q", got)
	}
	several := copyTestMap([]string{"first **one**\nsecond line", "# Reply\n\n- item"}, []*copyAt{copyLine(0, 0), copyLine(0, 1), nil, nil, copyLine(1, 0), nil, copyLine(1, 2)})
	if got := copyAll(several, []string{"first one", "second line", "", "alpha · now", "Reply", "", "• item"}, 0, 6); got != "first **one**\nsecond line\n\nalpha · now\n# Reply\n\n- item" {
		t.Fatalf("several: %q", got)
	}
	source := "first **styled** passage with `code` and more"
	row := "first styled passage with code and more"
	m := shownCopyMap([]string{source}, []*copyAt{copyLine(0, 0)}, []string{row})
	for _, check := range []struct {
		from, to int
		want     string
	}{
		{0, len(row), source},
		{0, len("first styled"), "first **styled**"},
		{strings.Index(row, "passage"), strings.Index(row, "passage") + 7, "passage"},
		{strings.Index(row, "with"), strings.Index(row, "with") + len("with code"), "with `code`"},
		{strings.Index(row, "styled") + 1, strings.Index(row, "styled") + 4, "tyl"},
	} {
		if got := copyCutAt(m, 0, 0, check.from, check.to); got != check.want {
			t.Fatalf("%q, want %q", got, check.want)
		}
	}
	hard := "passage 000  \npassage 001  \npassage 002  \n"
	hardMap := shownCopyMap([]string{hard}, []*copyAt{copyLine(0, 0), copyLine(0, 1), copyLine(0, 2)}, []string{"passage 000", "passage 001", "passage 002"})
	if got := copyCutAt(hardMap, 0, 2, 0, 11); got != "passage 000  \npassage 001  \npassage 002" {
		t.Fatalf("hard: %q", got)
	}
	if got := copyCutAt(hardMap, 1, 1, 3, 9); got != "sage 0" {
		t.Fatalf("hard cut: %q", got)
	}
}

func TestCopyingRenderedBlocksAndCaptionsKeepsTheirSource(t *testing.T) {
	blocks := "- alpha beta gamma\n\n> quoted words here\n\n## Heading words\n\n```\nlet value = 42;\n```"
	for _, width := range []int{80, 14} {
		m := renderedCopyMap(blocks, width)
		for _, word := range []string{"beta", "words", "Heading", "value"} {
			row, from, to := findShown(t, m, word)
			if got := copyCutAt(m, row, row, from, to); got != word {
				t.Fatalf("%d %q: %q", width, word, got)
			}
		}
	}
	m := renderedCopyMap(blocks, 80)
	for _, check := range [][2]string{{"alpha", "- alpha beta gamma"}, {"quoted", "> quoted words here"}, {"Heading", "## Heading words"}, {"value", "```\nlet value = 42;\n```"}} {
		row, _, _ := findShown(t, m, check[0])
		if got := copyCutAt(m, row, row, 0, len(m.rows[row].shown)); got != check[1] {
			t.Fatalf("%q: %q", check[0], got)
		}
	}
	list := renderedCopyMap("- one two\n- three four\n- five six", 80)
	first, two, _ := findShown(t, list, "two")
	last, _, five := findShown(t, list, "five")
	if got := copyCutAt(list, first, last, two, five); got != "two\n- three four\n- five" {
		t.Fatalf("list: %q", got)
	}
	caption := "before '/tmp/my_file name.txt' after"
	cm := renderedCopyMap(caption, 200)
	shown := cm.rows[0].shown
	file := strings.Index(shown, "my_file")
	if got := copyCutAt(cm, 0, 0, file+1, file+4); got != "'/tmp/my_file name.txt'" {
		t.Fatalf("caption: %q", got)
	}
	for _, width := range []int{160, 60, 24} {
		mapped := renderConversation(reportedQuote, width, boardLooks()[0].look, nil, nil)
		rows := make([]string, len(mapped.lines))
		qm := &copyMap{messages: []string{reportedQuote}}
		for index, line := range mapped.lines {
			rows[index] = lineText(line)
			qm.rows = append(qm.rows, newCopyRow(copyLine(0, mapped.sources[index]), rows[index], mapped.mentions[index]))
		}
		if got := copyAll(qm, rows, 0, len(rows)-1); got != reportedQuote {
			t.Fatalf("reported %d: %q", width, got)
		}
	}
}
