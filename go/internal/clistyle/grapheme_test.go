package clistyle

import (
	"strings"
	"testing"
)

func TestTableCutKeepsGraphemesWhole(t *testing.T) {
	for _, tc := range []struct{ text, cut string }{
		{"👩🏽\u200d💻abcde", "👩🏽\u200d💻a…"},
		{"👨\u200d👩\u200d👧\u200d👦abcde", "👨\u200d👩\u200d👧\u200d👦a…"},
		{"🇹🇼abcde", "🇹🇼a…"},
		{"e\u0301abcde", "e\u0301ab…"},
		{"文件abcde", "文…"},
	} {
		for _, depth := range []Depth{NoColor, ANSI16} {
			width := 4
			terminal := Terminal{Width: &width, Depth: depth}
			table := NewTable(ColumnName)
			table.SetIndent(0)
			table.AddRow(Cell{Text: tc.text, Token: TokenOK})
			var b strings.Builder
			if err := table.Write(&b, terminal); err != nil {
				t.Fatal(err)
			}
			want := terminal.Paint(TokenOK, tc.cut) + "\n"
			if got := b.String(); got != want {
				t.Errorf("cut %q = %q, want %q", tc.text, got, want)
			}
		}
	}
}

func TestFitKeepsJoinedEmojiInBothEnds(t *testing.T) {
	const left = "👩🏽\u200d💻"
	const right = "🇹🇼"
	if fitted := Fit(left+"abcdefgh"+right, 5, AlignLeft, TruncateMiddle); fitted != left+"…"+right || DisplayWidth(fitted) != 5 {
		t.Errorf("middle cut = %q", fitted)
	}
	if lines := FitLines(left+"abcdefgh"+right, 3, AlignLeft, TruncateEnd, 2); len(lines) != 2 || lines[0] != left+"a" || lines[1] != "bc…" {
		t.Errorf("wrapped graphemes = %q", lines)
	}
}

// Expected widths come from UnicodeWidthStr::width in the pinned Rust
// unicode-width 0.2.2 crate with default features disabled.
func TestUnicode16EmojiWidthMatchesRust(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		cells      int
	}{
		{"face", "\U0001fae9", 2},
		{"fingerprint", "\U0001fac6", 2},
		{"harp", "\U0001fa89", 2},
		{"face VS16", "\U0001fae9\U0000fe0f", 2},
		{"fingerprint VS16", "\U0001fac6\U0000fe0f", 2},
		{"harp VS16", "\U0001fa89\U0000fe0f", 2},
		{"face VS15", "\U0001fae9\U0000fe0e", 2},
		{"fingerprint VS15", "\U0001fac6\U0000fe0e", 2},
		{"harp VS15", "\U0001fa89\U0000fe0e", 2},
		{"with combining accent", "\U0001fae9\U00000301", 2},
		{"with adjacent CJK", "文\U0001fac6件", 6},
		{"with adjacent new emoji", "\U0001fa89\U0001fae9", 4},
		{"emoji ZWJ around new emoji", "👩🏽\U0000200d💻\U0001fa89👨\U0000200d👩\U0000200d👧\U0000200d👦", 6},
		{"joined new emoji after old", "😀\U0000200d\U0001fae9", 2},
		{"joined new emoji before old", "\U0001fae9\U0000200d😀", 2},
		{"non-modifier base plus skin tone", "\U0001fac6🏽", 4},
		{"two skin tones", "\U0001fa89🏽🏻", 6},
		{"VS16 then skin tone", "\U0001fac6\U0000fe0f🏽", 4},
		{"accent then skin tone", "\U0001fac6\U00000301🏽", 4},
		{"standalone CJK", "文件", 4},
		{"ordinary text presentation", "☀\U0000fe0e", 1},
		{"ordinary emoji presentation", "☀\U0000fe0f", 2},
		{"skin tone modifier", "👍🏽", 2},
		{"joined skin tone", "👩🏽\U0000200d💻", 2},
		{"flag", "🇹🇼", 2},
		{"combining accent", "e\U00000301", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := DisplayWidth(tc.text); got != tc.cells {
				t.Errorf("DisplayWidth(%q) = %d, Rust = %d", tc.text, got, tc.cells)
			}
			if got := Fit(tc.text, tc.cells+1, AlignLeft, TruncateEnd); got != tc.text+" " {
				t.Errorf("Fit(%q) = %q, want one cell of padding", tc.text, got)
			}
		})
	}
}

func TestFitCutsUnicode16EmojiAsTwoCells(t *testing.T) {
	const emoji = "\U0001fae9"
	if got := Fit(emoji+"abcde", 2, AlignLeft, TruncateEnd); got != "… " {
		t.Errorf("end cut = %q, want one ellipsis and one space", got)
	}
	if got := Fit("abcdef"+emoji, 5, AlignLeft, TruncateMiddle); got != "ab…"+emoji {
		t.Errorf("middle cut = %q, want complete two-cell emoji", got)
	}
	if got := FitLines(emoji+" abc", 3, AlignLeft, TruncateEnd, 2); len(got) != 2 || got[0] != emoji+" " || got[1] != "abc" {
		t.Errorf("wrap = %q, want emoji followed by abc on a new line", got)
	}
}
