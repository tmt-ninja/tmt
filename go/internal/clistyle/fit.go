package clistyle

import (
	"strconv"
	"strings"
	"unicode"

	"github.com/rivo/uniseg"
)

// Align places padding around text that fits within a cell.
type Align uint8

const (
	AlignLeft Align = iota
	AlignRight
	AlignCenter
)

// Truncate determines which text an ellipsis replaces.
type Truncate uint8

const (
	TruncateEnd Truncate = iota
	TruncateMiddle
)

// Escape renders terminal controls and Unicode line separators visibly.
func Escape(text string) string {
	if strings.IndexFunc(text, needsEscape) < 0 {
		return text
	}
	var out strings.Builder
	out.Grow(len(text))
	for _, char := range text {
		switch char {
		case '\t':
			out.WriteString(`\t`)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		default:
			if needsEscape(char) {
				out.WriteString(`\u{`)
				out.WriteString(strconv.FormatInt(int64(char), 16))
				out.WriteByte('}')
			} else {
				out.WriteRune(char)
			}
		}
	}
	return out.String()
}

func needsEscape(char rune) bool {
	return unicode.IsControl(char) || char == '\u2028' || char == '\u2029'
}

// DisplayWidth measures literal text in terminal cells, including grapheme
// sequences. Escape untrusted text before measuring a displayed cell.
func DisplayWidth(text string) int {
	width := 0
	for rest, state := text, -1; rest != ""; {
		var cells int
		_, rest, cells, state = NextDisplayGrapheme(rest, state)
		width += cells
	}
	return width
}

// NextDisplayGrapheme preserves uniseg's cluster boundaries and iterator state
// and reports the cluster's display width. Pass -1 for the first cluster.
func NextDisplayGrapheme(text string, state int) (cluster, rest string, width, next int) {
	cluster, rest, width, next = uniseg.FirstGraphemeClusterInString(text, state)
	if len(cluster) >= 4 {
		width = unicode16EmojiWidth(cluster, width)
	}
	return
}

// uniseg 0.4.7 segments these three Unicode 16 emoji as pictographs but
// lacks their wide presentation. Rust also counts skin tones separately
// when they follow one of these non-modifier bases.
func unicode16EmojiWidth(cluster string, width int) int {
	wide := false
	newBase := false
	var toneWidth int
	for _, r := range cluster {
		switch {
		case r == '\U0001fae9' || r == '\U0001fac6' || r == '\U0001fa89':
			wide, newBase = true, true
		case r == '\u200d':
			newBase = false
		case newBase && r >= '\U0001f3fb' && r <= '\U0001f3ff':
			toneWidth += 2
		}
	}
	if wide {
		return max(2, width) + toneWidth
	}
	return width
}

// Fit escapes, pads or cuts text to exactly cells display cells.
func Fit(text string, cells int, align Align, truncate Truncate) string {
	if cells <= 0 {
		return ""
	}
	text = Escape(text)
	used := DisplayWidth(text)
	if used <= cells {
		pad := cells - used
		before := 0
		switch align {
		case AlignRight:
			before = pad
		case AlignCenter:
			before = pad / 2
		}
		return strings.Repeat(" ", before) + text + strings.Repeat(" ", pad-before)
	}
	room := cells - 1
	if truncate == TruncateMiddle {
		front, frontCells := textHead(text, room-room/2)
		back := text
		backCells := used
		state := -1
		for backCells > room/2 && back != "" {
			var width int
			_, back, width, state = NextDisplayGrapheme(back, state)
			backCells -= width
		}
		return front + strings.Repeat(" ", room-frontCells-backCells) + "…" + back
	}
	front, frontCells := textHead(text, room)
	return front + "…" + strings.Repeat(" ", room-frontCells)
}

// FitLines wraps at whitespace when possible and ellipsizes the final line.
// A maximum of zero selects ordinary single-line fitting.
func FitLines(text string, cells int, align Align, truncate Truncate, maxLines int) []string {
	if maxLines <= 0 || cells <= 0 {
		return []string{Fit(text, cells, align, truncate)}
	}
	remaining := Escape(text)
	lines := make([]string, 0)
	for len(lines) < maxLines {
		if len(lines)+1 == maxLines || DisplayWidth(remaining) <= cells {
			return append(lines, Fit(remaining, cells, align, TruncateEnd))
		}
		prefix, _ := textHead(remaining, cells)
		if prefix == "" {
			return append(lines, Fit(remaining, cells, align, TruncateEnd))
		}
		split := len(prefix)
		for rest, state := prefix, -1; rest != ""; {
			i := len(prefix) - len(rest)
			var cluster string
			cluster, rest, _, state = uniseg.FirstGraphemeClusterInString(rest, state)
			if i > 0 && strings.TrimSpace(cluster) == "" {
				split = i
			}
		}
		lines = append(lines, Fit(strings.TrimRightFunc(remaining[:split], unicode.IsSpace), cells, align, TruncateEnd))
		remaining = trimLeadingSpace(remaining[split:])
	}
	return lines
}

func trimLeadingSpace(text string) string {
	state := -1
	for text != "" {
		cluster, rest, _, next := uniseg.FirstGraphemeClusterInString(text, state)
		if strings.TrimSpace(cluster) != "" {
			break
		}
		text, state = rest, next
	}
	return text
}

func textHead(text string, cells int) (string, int) {
	used := 0
	for rest, state := text, -1; rest != ""; {
		i := len(text) - len(rest)
		var width int
		_, rest, width, state = NextDisplayGrapheme(rest, state)
		if used+width > cells {
			return text[:i], used
		}
		used += width
	}
	return text, used
}
