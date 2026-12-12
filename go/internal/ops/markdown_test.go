package ops

import (
	"slices"
	"strings"
	"testing"
)

// reportedQuote is a reported message whose quote lines alternate with answers.
const reportedQuote = `> "1. STATE 欄是不是拿掉「Needs you」？"
拿掉，這沒啥用
> "2. 標題列要不要顯示總數（○ N todo）？"
要
> "3. 是不是只算指派給你的待辦？"
任何只要在清單的都算`

func mappedText(mapped mdMapped) []string {
	var rows []string
	for _, line := range mapped.lines {
		var row strings.Builder
		for _, span := range line.Spans {
			row.WriteString(span.Content)
		}
		rows = append(rows, row.String())
	}
	return rows
}

func TestReportedQuoteSoftBreaksKeepOneGutterWithoutAccumulatingIndent(t *testing.T) {
	look := boardLooks()[0].look
	for _, width := range []int{160, 100, 80, 60, 40, 24} {
		mapped := renderConversation(reportedQuote, width, look, nil, nil)
		for index, row := range mappedText(mapped) {
			body, ok := strings.CutPrefix(row, "▎ ")
			if !ok || strings.HasPrefix(body, " ") || mapped.lines[index].Width() > width || mapped.sources[index] >= 6 {
				t.Fatalf("%d/%d: %q from line %d", width, index, row, mapped.sources[index])
			}
		}
		if width == 160 {
			want := []string{`▎ "1. STATE 欄是不是拿掉「Needs you」？"`, "▎ 拿掉，這沒啥用", `▎ "2. 標題列要不要顯示總數（○ N todo）？"`, "▎ 要",
				`▎ "3. 是不是只算指派給你的待辦？"`, "▎ 任何只要在清單的都算"}
			if got := mappedText(mapped); !slices.Equal(got, want) || !slices.Equal(mapped.sources, []int{0, 1, 2, 3, 4, 5}) {
				t.Fatalf("%q %v", got, mapped.sources)
			}
		}
	}
}

func TestMessageFilePathsAreBasenameChipsAndSlashCommandsStayProse(t *testing.T) {
	look := boardLooks()[0].look
	for source, shown := range map[string]string{
		"/tmp/report_name.txt":                 "⧉ report_name.txt",
		"see '/tmp/my report_name.txt' now":    "see ⧉ my report_name.txt now",
		`"/tmp/一個 檔案.txt"`:                     "⧉ 一個 檔案.txt",
		"/compact /review See (/tmp/a/b.txt).": "/compact /review See (⧉ b.txt).",
	} {
		mapped := renderConversation(source, 200, look, nil, nil)
		if got := mappedText(mapped); !slices.Equal(got, []string{shown}) {
			t.Fatalf("%q: %q", source, got)
		}
	}
}

func TestIssueURLsShortenOnlyForGitHubIssueAndPullPaths(t *testing.T) {
	if label, ok := issueLabel("https://github.com/owner/repo/pull/42?view=split"); !ok || label != "owner/repo#42" {
		t.Fatal(label)
	}
	for _, value := range []string{"https://github.com.evil/o/r/pull/42", "https://github.com/o/r/blob/42", "https://github.com/o/r/issues/no", "javascript:x"} {
		if _, ok := issueLabel(value); ok {
			t.Fatal(value)
		}
	}
	rows := strings.Join(mappedText(renderMarkdown("See #42, <https://github.com/o/r/issues/7>. `https://github.com/o/r/pull/9`", 100, boardLooks()[0].look, nil)), "")
	if !strings.Contains(rows, "#42, o/r#7.") || !strings.Contains(rows, "https://github.com/o/r/pull/9") {
		t.Fatal(rows)
	}
}

func TestFencesKeepTheirSourcePayloadAcrossWraps(t *testing.T) {
	for _, c := range []struct{ source, payload, language string }{
		{"```rust\n  a long code line  \n\n  b\n```\n", "  a long code line  \n\n  b\n", "rust"},
		{"  ```\r\n   x  \r\n  ```\r\n", "   x  \r\n", ""},
		{"> ```text\n> x  \n>   y\n> ```\n", "x  \n  y\n", "text"},
		{"~~~\n  x", "  x", ""},
	} {
		for _, width := range []int{5, 80} {
			mapped := renderConversation(c.source, width, boardLooks()[0].look, nil, nil)
			if len(mapped.fences) != 1 || mapped.fences[0].fence.body == nil || *mapped.fences[0].fence.body != c.payload ||
				mapped.fences[0].fence.language != c.language || mapped.sources[mapped.fences[0].row] != 1 {
				t.Fatalf("%q at %d: %+v", c.source, width, mapped.fences)
			}
		}
	}
}

func TestCommandsAreFoundInMarkedSpansShellFencesAndConsoleLines(t *testing.T) {
	source := "run `! tmt ops sq ls` and\n\n```sh\necho hi\n```\n\n```console\n$ ls -la\nout\n$ pwd\n```\n"
	var shown []string
	for _, command := range scanCommands(source) {
		shown = append(shown, command.command.text)
	}
	if !slices.Equal(shown, []string{"tmt ops sq ls", "echo hi", "ls -la", "pwd"}) {
		t.Fatalf("%q", shown)
	}
}
