package output

import (
	"fmt"
	"strings"
	"unicode"
)

// RustDebug is Rust's Debug of a str (char::escape_debug): the quote
// and the backslash escaped, the short forms for tab, return, newline and
// NUL, and any other character that is not printable as \u{hex}. A printable
// character stays as it is, and a byte that is not UTF-8 is U+FFFD, as in
// the String native holds. Printable is Go's unicode.IsPrint here: Rust's
// own table, and its escaping of a combining mark, are not reproduced, so
// the text is exact for the paths and names that occur and may differ for an
// exotic character.
func RustDebug(text string) string {
	var out strings.Builder
	out.WriteByte('"')
	for _, char := range text {
		switch char {
		case 0:
			out.WriteString(`\0`)
		case '\t':
			out.WriteString(`\t`)
		case '\r':
			out.WriteString(`\r`)
		case '\n':
			out.WriteString(`\n`)
		case '"', '\\':
			out.WriteByte('\\')
			out.WriteRune(char)
		default:
			if unicode.IsPrint(char) {
				out.WriteRune(char)
			} else {
				fmt.Fprintf(&out, "\\u{%x}", char)
			}
		}
	}
	out.WriteByte('"')
	return out.String()
}
