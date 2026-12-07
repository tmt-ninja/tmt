package api

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

// TestLazyDiscoveryFollowsNativeOrder pins native api_command.rs:59-89 for a
// session whose root is discovered lazily: an invalid envelope and the
// constant capabilities never discover, a refused discovery answers
// unavailable and leaves the session unbound, and the next request that
// needs paths discovers again and is served from that root.
func TestLazyDiscoveryFollowsNativeOrder(t *testing.T) {
	dir := t.TempDir()
	calls, refuse := 0, true
	server := Server{Discover: func() (Server, bool) {
		calls++
		if refuse {
			return Server{}, false
		}
		return Server{Root: home.Root{Dir: dir, Database: filepath.Join(dir, home.DatabaseName)}}, true
	}}
	session := server.newRequestSession()
	step := func(body string, wantCalls int, want string) {
		t.Helper()
		result, err := session.respond([]byte(body))
		if err != nil || calls != wantCalls || !strings.Contains(string(result.Body), want) {
			t.Fatalf("%s: calls=%d (want %d) body=%s err=%v; want %q", body, calls, wantCalls, result.Body, err, want)
		}
	}
	step(`{"version":1}`, 0, "API_INPUT_INVALID")
	step(`{"version":1,"operation":"capabilities","input":{}}`, 0, `"operations"`)
	step(`{"version":1,"operation":"storage.root","input":{}}`, 1, "API_UNAVAILABLE")
	if session.discover == nil {
		t.Fatal("a refused discovery bound the session")
	}
	refuse = false
	step(`{"version":1,"operation":"storage.root","input":{}}`, 2, `"dataRoot":`)
	step(`{"version":1,"operation":"storage.root","input":{}}`, 2, `"dataRoot":`)
	session.flushLifecycle()
	if err := session.close(); err != nil {
		t.Fatal(err)
	}
}
