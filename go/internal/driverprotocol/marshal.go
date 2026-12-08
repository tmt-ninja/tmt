package driverprotocol

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
)

// marshalJSON is internal/output's Marshal, which defines it: json.Marshal
// with serde_json's string escapes. This pure leaf may import no TMT package,
// so it keeps the one expression; TestMarshalWritesSerdeEscapes holds it to
// the same text as output.Marshal.
func marshalJSON(value any) ([]byte, error) {
	return jsonv2.Marshal(value, json.DefaultOptionsV1(), jsontext.EscapeForHTML(false), jsontext.EscapeForJS(false))
}
