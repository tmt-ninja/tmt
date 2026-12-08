package output

import (
	"bytes"
	"encoding/json"
	"io"
)

// EncodeJSON writes one JSON document and a newline, as every --json report
// and every JSON file of TMT is written: native's serde_json text. indent is
// the pretty-print unit, or empty for the compact form.
//
// serde_json escapes only the quote, the backslash and bytes below 0x20, and
// writes every other character raw (serde_json 1.0.151 ser.rs ESCAPE table).
// encoding/json agrees on those and on HTML characters once SetEscapeHTML is
// off, but also escapes U+2028 and U+2029: those two escapes are written raw
// here. Nothing else is rewritten.
func EncodeJSON(w io.Writer, value any, indent string) error {
	var text bytes.Buffer
	encoder := json.NewEncoder(&text)
	encoder.SetEscapeHTML(false)
	if indent != "" {
		encoder.SetIndent("", indent)
	}
	if err := encoder.Encode(value); err != nil {
		return err
	}
	_, err := w.Write(rawLineSeparators(text.Bytes()))
	return err
}

// rawLineSeparators replaces the escapes of U+2028 and U+2029 in encoded JSON
// by the characters. A backslash occurs only inside a string and always
// starts an escape of two bytes (six for a code unit), so walking escape by
// escape never mistakes the text of an escaped backslash followed by "u2028"
// for the escape of the separator.
func rawLineSeparators(encoded []byte) []byte {
	if !bytes.Contains(encoded, []byte(`\u202`)) {
		return encoded
	}
	out := make([]byte, 0, len(encoded))
	for i := 0; i < len(encoded); i++ {
		if encoded[i] != '\\' || i+1 >= len(encoded) {
			out = append(out, encoded[i])
			continue
		}
		if i+5 < len(encoded) && encoded[i+1] == 'u' && string(encoded[i+2:i+5]) == "202" &&
			(encoded[i+5] == '8' || encoded[i+5] == '9') {
			// U+2028 is E2 80 A8 and U+2029 is E2 80 A9 in UTF-8.
			out = append(out, 0xe2, 0x80, 0xa8+encoded[i+5]-'8')
			i += 5
			continue
		}
		out = append(out, encoded[i], encoded[i+1])
		i++
	}
	return out
}
