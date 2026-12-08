package usage

import (
	"encoding/json"
	"strings"
	"testing"
)

// The resume driver state is bounded at 4096 bytes of its JSON text, counted
// as serde writes it: a kept member of a thousand ampersands fits.
func TestStateBoundCountsSerdeBytes(t *testing.T) {
	text := strings.Repeat("&", 1000)
	state, _ := Encode(map[string]json.RawMessage{"model": json.RawMessage(`"` + text + `"`)},
		&ContextReading{Tokens: 1, ObservedAtMs: 2}, nil)
	if state == nil || !strings.Contains(state.JSON, text) {
		t.Fatalf("state %+v", state)
	}
}
