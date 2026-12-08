package driverprotocol

import (
	"strings"
	"testing"
)

// An answer is bounded by its operation's output bytes, counted as serde
// writes them: an error message of a thousand ampersands fits 4 KiB.
func TestResponseBoundCountsSerdeBytes(t *testing.T) {
	text := strings.Repeat("&", 1000)
	answer := string(boundedResponse[Empty](OpInput, nil, NewDriverError(ErrorFailed, text)))
	if !strings.Contains(answer, text) {
		t.Fatalf("%d bytes: %.120s", len(answer), answer)
	}
}
