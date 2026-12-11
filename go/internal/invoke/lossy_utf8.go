package invoke

import (
	"strings"
	"unicode/utf8"
)

// LossyUTF8 matches Rust's from_utf8_lossy: one replacement for each
// malformed sequence, including a valid incomplete prefix of a rune.
func LossyUTF8(text string) string {
	if utf8.ValidString(text) {
		return text
	}
	var decoded strings.Builder
	decoded.Grow(len(text))
	for len(text) != 0 {
		r, size := utf8.DecodeRuneInString(text)
		if r == utf8.RuneError && size == 1 {
			for size < len(text) && !utf8.FullRuneInString(text[:size+1]) {
				size++
			}
			decoded.WriteRune(utf8.RuneError)
		} else {
			decoded.WriteString(text[:size])
		}
		text = text[size:]
	}
	return decoded.String()
}
