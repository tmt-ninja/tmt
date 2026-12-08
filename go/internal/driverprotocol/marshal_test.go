package driverprotocol

import (
	"encoding/json"
	"testing"
	"time"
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

// Legacy omitempty is part of the same definition: encoding/json omits a zero
// number, false, an empty string, a nil pointer, an empty slice and an empty
// map, and still writes a zero time.Time and an empty struct. The expected
// text is what encoding/json wrote before the calls moved, and the row also
// compares with encoding/json itself. The same value and text stand in the
// three packages.
func TestMarshalKeepsLegacyOmitempty(t *testing.T) {
	type empty struct{}
	value := struct {
		Number  uint64            `json:"number,omitempty"`
		Float   float64           `json:"float,omitempty"`
		Flag    bool              `json:"flag,omitempty"`
		Text    string            `json:"text,omitempty"`
		Pointer *int              `json:"pointer,omitempty"`
		Slice   []string          `json:"slice,omitempty"`
		Map     map[string]string `json:"map,omitempty"`
		Raw     json.RawMessage   `json:"raw,omitempty"`
		Time    time.Time         `json:"time,omitempty"`
		Struct  empty             `json:"struct,omitempty"`
		Kept    int               `json:"kept"`
	}{Slice: []string{}, Map: map[string]string{}}
	const want = `{"time":"0001-01-01T00:00:00Z","struct":{},"kept":0}`
	legacy, legacyErr := json.Marshal(value)
	got, err := marshalJSON(value)
	if err != nil || legacyErr != nil || string(got) != want || string(legacy) != want {
		t.Fatalf("%s (%v), encoding/json %s (%v), want %s", got, err, legacy, legacyErr, want)
	}
}
