package storage

import (
	"encoding/json"
	"strings"
	"testing"
)

// The stored driver state is bounded at 4096 bytes of its JSON text. A member
// native wrote with a thousand ampersands is a document of about a thousand
// bytes as serde writes it; written with each as six it was over the bound.
func TestDriverStateBoundCountsSerdeBytes(t *testing.T) {
	text := strings.Repeat("&", 1000)
	encoded, err := encodeDriverState(map[string]json.RawMessage{"kept": json.RawMessage(`"` + text + `"`)})
	if err != nil || encoded != `{"kept":"`+text+`"}` {
		t.Fatalf("%d bytes (%v)", len(encoded), err)
	}
}
