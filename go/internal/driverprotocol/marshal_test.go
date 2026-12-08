package driverprotocol

import (
	"encoding/json"
	"testing"
)

// The same value and the same expected text stand in internal/output,
// internal/jobcalendar and internal/driverprotocol: the two pure leaves may
// import no TMT package, so each keeps a private copy of output.Marshal's one
// expression, and these rows keep the three from drifting. The text is
// encoding/json's document (null for a nil slice, sorted map keys, a raw
// member compacted, U+FFFD for a byte that is not UTF-8) with serde_json's
// escapes: the angle brackets, the ampersand and U+2028 raw.
func TestMarshalWritesSerdeEscapes(t *testing.T) {
	value := struct {
		B   []string          `json:"b"`
		M   map[string]string `json:"m,omitempty"`
		Raw json.RawMessage   `json:"raw"`
		T   string            `json:"t"`
	}{
		M:   map[string]string{"z": "1", "a": "2"},
		Raw: json.RawMessage(`{"z":1, "a":"x&y"}`),
		T:   "<&>" + string(rune(0x2028)) + string([]byte{0xff}),
	}
	want := `{"b":null,"m":{"a":"2","z":"1"},"raw":{"z":1,"a":"x&y"},"t":"<&>` +
		string(rune(0x2028)) + string(rune(0xfffd)) + `"}`
	got, err := marshalJSON(value)
	if err != nil || string(got) != want {
		t.Fatalf("%q (%v), want %q", got, err, want)
	}
}
