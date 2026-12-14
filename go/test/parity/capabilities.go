package parity

import (
	"encoding/json"
	"strings"
	"testing"
)

// DigestOperations is the ordered prefix added to capabilities after the
// pinned Rust CLI. Keep this expectation independent of the API dispatcher.
func DigestOperations() []string {
	return []string{
		"digest.rhythm", "digest.rules.list", "digest.rules.show", "digest.rules.history",
		"digest.rules.set", "digest.rules.revert", "digest.rules.evaluate", "digest.rules.dry-run", "digest.rules.effect",
	}
}

// WantCapabilities preserves every byte outside the added operation names.
func WantCapabilities(t testing.TB, pinned string) string {
	t.Helper()
	const start = `"operations":[`
	if strings.Count(pinned, start) != 1 {
		t.Fatalf("missing native capabilities: %s", pinned)
	}
	prefix, err := json.Marshal(DigestOperations())
	if err != nil {
		t.Fatal(err)
	}
	return strings.Replace(pinned, start, start+string(prefix[1:len(prefix)-1])+",", 1)
}
