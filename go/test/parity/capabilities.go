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
		"digest.rhythm", "digest.rules.counts", "digest.rules.list", "digest.rules.show", "digest.rules.history",
		"digest.rules.set", "digest.rules.revert", "digest.rules.delete", "digest.rules.evaluate", "digest.rules.dry-run", "digest.rules.effect",
	}
}

// BoardOperations is the ordered suffix added by the Go board reads and the
// session-only working state read (#8040).
func BoardOperations() []string {
	return []string{"board.flow", "board.members", "board.config", "board.rooms", "board.inbox", "working.read"}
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
	suffix, err := json.Marshal(BoardOperations())
	if err != nil {
		t.Fatal(err)
	}
	const last = `"extensions.uses"]`
	if strings.Count(pinned, last) != 1 {
		t.Fatalf("unexpected native operations tail: %s", pinned)
	}
	withPrefix := strings.Replace(pinned, start, start+string(prefix[1:len(prefix)-1])+",", 1)
	return strings.Replace(withPrefix, last, `"extensions.uses",`+string(suffix[1:]), 1)
}
