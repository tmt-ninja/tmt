package output

import (
	"bytes"
	"strings"
	"testing"
)

// Native writes strings with serde_json, which escapes only the quote, the
// backslash and bytes below 0x20 (serde_json 1.0.151 ser.rs ESCAPE table
// :2147-2165: the short forms for backspace, tab, newline, form feed and
// return, the rest as four lower hex digits) and writes every other
// character raw. encoding/json also escapes U+2028 and U+2029, and writes a
// byte that is not UTF-8 as an escaped U+FFFD.
func TestEncodeJSONWritesStringsAsSerdeDoes(t *testing.T) {
	const slash = "\\"
	ls, ps, replacement := string(rune(0x2028)), string(rune(0x2029)), string(rune(0xfffd))
	control, escaped := "", ""
	short := map[byte]string{8: "b", 9: "t", 10: "n", 12: "f", 13: "r"}
	for b := byte(0); b < 0x20; b++ {
		control += string(rune(b))
		if letter, ok := short[b]; ok {
			escaped += slash + letter
		} else {
			escaped += slash + "u00" + string("0123456789abcdef"[b>>4]) + string("0123456789abcdef"[b&15])
		}
	}
	quote := `"`
	for _, row := range []struct{ name, text, want string }{
		{"line and paragraph separators stay raw", "a" + ls + "b" + ps + "c", "a" + ls + "b" + ps + "c"},
		{"the six characters of an escape stay six characters", "x" + slash + "u2028y" + slash + "u2029z",
			"x" + slash + slash + "u2028y" + slash + slash + "u2029z"},
		{"a backslash before a real separator", "x" + slash + ls, "x" + slash + slash + ls},
		{"quote and backslash", "q" + quote + "b" + slash, "q" + slash + quote + "b" + slash + slash},
		{"every byte below 0x20", control, escaped},
		{"angle brackets, ampersand and DEL stay raw", "<&>" + string(rune(0x7f)), "<&>" + string(rune(0x7f))},
		{"other characters stay raw", string([]rune{0xe9, 0x85, 0x200b, 0x1f600}), string([]rune{0xe9, 0x85, 0x200b, 0x1f600})},
		{"a real replacement character stays raw", "a" + replacement + "b", "a" + replacement + "b"},
		{"the six characters of an escaped replacement stay six characters", "a" + slash + "ufffdb", "a" + slash + slash + "ufffdb"},
		{"a byte that is not UTF-8 is the replacement character, raw", "a" + string([]byte{0xff}) + "b", "a" + replacement + "b"},
	} {
		var out bytes.Buffer
		want := quote + row.want + quote + "\n"
		if err := EncodeJSON(&out, row.text, ""); err != nil || out.String() != want {
			t.Errorf("%s: %q (%v), want %q", row.name, out.String(), err, want)
		}
	}
	// A member name and a nested value are strings too; the indented form
	// changes only the layout.
	var out bytes.Buffer
	want := "{\n  " + quote + "k" + ls + quote + ": [\n    " + quote + "v" + ps + quote + "\n  ]\n}\n"
	if err := EncodeJSON(&out, map[string][]string{"k" + ls: {"v" + ps}}, "  "); err != nil || out.String() != want {
		t.Errorf("indented: %q (%v), want %q", out.String(), err, want)
	}
	if strings.Contains(out.String(), slash+"u20") {
		t.Errorf("an escape is left: %q", out.String())
	}
}

// The indented form is encoding/json's Encoder layout: an empty array and an
// empty object stay on one line.
func TestEncodeJSONIndentsEmptyContainersOnOneLine(t *testing.T) {
	var out bytes.Buffer
	err := EncodeJSON(&out, map[string]any{"a": []int{}, "n": []any{map[string]any{}}, "o": map[string]int{}}, "  ")
	want := "{\n  \"a\": [],\n  \"n\": [\n    {}\n  ],\n  \"o\": {}\n}\n"
	if err != nil || out.String() != want {
		t.Fatalf("%q (%v), want %q", out.String(), err, want)
	}
}
