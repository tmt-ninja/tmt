package output

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
)

// Marshal is json.Marshal with native's string escapes. serde_json escapes
// only the quote, the backslash and bytes below 0x20, and writes every other
// character raw; encoding/json also escapes the angle brackets, the ampersand,
// U+2028 and U+2029, six bytes for one, which changes the text a person reads
// and what a byte bound measures. Everything else is encoding/json's
// document: null for a nil slice, sorted map keys, a raw member compacted,
// U+FFFD for a byte that is not UTF-8. A member that is already JSON text is
// copied as it stands.
//
// Every package that writes JSON native also writes uses this. The two pure
// leaves that may import no TMT package, internal/jobcalendar and
// internal/driverprotocol, keep a private marshalJSON with the same
// expression; one row in each package's tests holds the three to one text.
func Marshal(value any) ([]byte, error) {
	return jsonv2.Marshal(value, json.DefaultOptionsV1(), jsontext.EscapeForHTML(false), jsontext.EscapeForJS(false))
}
