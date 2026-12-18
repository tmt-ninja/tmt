package colabdecoder

import (
	"encoding/json"
	"fmt"
	"testing"
)

// serde_json escapes the quote, the backslash and control characters, five of
// them with a letter, and copies every other byte.
func TestJSONStringEscapesOnlyWhatTheNativeWriterDoes(t *testing.T) {
	letters := map[byte]string{'"': `\"`, '\\': `\\`, '\b': `\b`, '\f': `\f`, '\n': `\n`, '\r': `\r`, '\t': `\t`}
	for c := range 256 {
		want := letters[byte(c)]
		if want == "" {
			want = string([]byte{byte(c)})
			if c < 0x20 {
				want = fmt.Sprintf(`\u%04x`, c)
			}
		}
		for _, around := range [][2]string{{"", ""}, {"a", "b"}, {"中", "😀"}, {"\n", "\""}} {
			pre, post := letters['\n'], letters['"']
			if around[0] != "\n" {
				pre, post = around[0], around[1]
			}
			got := string(appendJSONString(nil, around[0]+string([]byte{byte(c)})+around[1]))
			if got != `"`+pre+want+post+`"` {
				t.Fatalf("byte %#x: %s", c, got)
			}
			var back string
			if c < 0x80 && (json.Unmarshal([]byte(got), &back) != nil || back != around[0]+string([]byte{byte(c)})+around[1]) {
				t.Fatalf("byte %#x does not read back: %s", c, got)
			}
		}
	}
}
