package callersession

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func testBinding() core.Binding {
	start := "pane-start"
	return core.Binding{ID: "binding", IdentityID: "identity", PaneID: "%1", PanePID: 20, PaneIncarnation: &start,
		Server: core.ServerEvidence{Host: "tmux", ID: "server", Socket: "/tmp/test.sock", PID: 10, StartTime: "server-start"}}
}

func testKey() Key {
	pid := uint32(30)
	return BindingKey("claude", Coordinates{Session: "thread", RuntimePID: &pid}, testBinding())
}

// nativeBindingHint is the version 2 binding entry native
// caller_refusals/tests.rs
// version_2_binding_and_caller_hints_still_read_and_never_match_a_nested_key
// writes for its key().
const nativeBindingHint = `{"version":2,"entries":[{"key":{"harness":"claude","session":"thread","runtime_pid":30,"target":{"binding":{"binding":"binding","pane":"%1","pane_pid":20,"pane_incarnation":"pane-start","host":"tmux","server":"server","socket":"/tmp/test.sock","server_pid":10,"server_incarnation":"server-start"}}},"refused_at_ms":100,"layer":"binding"}]}`

// TestRefusalsMatchNativeBytesAndBounds pins native caller_refusals.rs: a
// remembered binding hint is native's exact bytes, a native-written file
// reads back, a hit expires after the TTL without refreshing, the 64 KiB
// bound holds (trailing whitespace inside it reads), and a read never
// creates the file.
func TestRefusalsMatchNativeBytesAndBounds(t *testing.T) {
	dir := t.TempDir()
	cache := InDirectory(dir)
	if _, ok := cache.Lookup(testKey(), 100); ok {
		t.Fatal("empty cache hit")
	}
	if _, err := os.Stat(cache.path); !os.IsNotExist(err) {
		t.Fatalf("a read created the cache: %v", err)
	}
	cache.Remember(testKey(), "binding", 100)
	written, err := os.ReadFile(cache.path)
	if err != nil || string(written) != nativeBindingHint {
		t.Fatalf("written = %s (%v)\nnative = %s", written, err, nativeBindingHint)
	}
	if info, _ := os.Stat(cache.path); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", info.Mode().Perm())
	}
	if layer, ok := cache.Lookup(testKey(), 101); !ok || layer != "binding" {
		t.Fatalf("hit = %q %v", layer, ok)
	}
	if _, ok := cache.Lookup(testKey(), 100+TTLMs); ok {
		t.Fatal("an expired hint hit")
	}
	padded := append([]byte(nativeBindingHint), bytes.Repeat([]byte(" "), maxBytes-len(nativeBindingHint))...)
	if err := os.WriteFile(cache.path, padded, 0o600); err != nil {
		t.Fatal(err)
	}
	if layer, ok := cache.Lookup(testKey(), 101); !ok || layer != "binding" {
		t.Fatalf("native-written padded file: %q %v", layer, ok)
	}
	if err := os.WriteFile(cache.path, append(padded, ' '), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := cache.Lookup(testKey(), 101); ok {
		t.Fatal("an oversized file hit")
	}
	if err := os.WriteFile(cache.path, []byte(strings.Replace(nativeBindingHint, `"version":2`, `"version":1`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := cache.Lookup(testKey(), 101); ok {
		t.Fatal("an older version hit")
	}
	other := testBinding()
	other.PanePID = 21
	pid := uint32(30)
	cache.Remember(testKey(), "binding", 100)
	if _, ok := cache.Lookup(BindingKey("claude", Coordinates{Session: "thread", RuntimePID: &pid}, other), 101); ok {
		t.Fatal("a changed pane coordinate hit")
	}
}

// TestRefusalsKeepNativeBoundAndOrder pins native eviction: at most 32
// entries, oldest first out, and expired entries pruned on the next refusal.
func TestRefusalsKeepNativeBoundAndOrder(t *testing.T) {
	cache := InDirectory(t.TempDir())
	keyFor := func(i int) Key {
		return BindingKey("claude", Coordinates{Session: "s" + string(rune('a'+i%26)) + string(rune('a'+i/26))}, testBinding())
	}
	for i := range maxEntries + 1 {
		cache.Remember(keyFor(i), "binding", uint64(100+i))
	}
	doc, ok := cache.read()
	if !ok || len(doc.Entries) != maxEntries {
		t.Fatalf("entries = %d %v", len(doc.Entries), ok)
	}
	if _, ok := cache.Lookup(keyFor(0), 200); ok {
		t.Fatal("the oldest entry was not evicted")
	}
	cache.Remember(keyFor(99), "budget", 100+TTLMs+maxEntries)
	if doc, _ := cache.read(); len(doc.Entries) != 1 {
		t.Fatalf("expired entries kept: %d", len(doc.Entries))
	}
}
