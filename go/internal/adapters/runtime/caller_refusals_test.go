package runtime

import (
	"bytes"
	"encoding/json/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func refusalFixtureBinding() core.Binding {
	start := "pane-start"
	return core.Binding{ID: "binding", IdentityID: "identity", PaneID: "%1", PanePID: 20, PaneIncarnation: &start,
		Server: core.ServerEvidence{Host: "tmux", ID: "server", Socket: "/tmp/test.sock", PID: 10, StartTime: "server-start"}}
}

func refusalFixtureKey() CallerRefusalKey {
	pid := uint32(30)
	return BindingRefusalKey(core.DriverClaude, "thread", &pid, refusalFixtureBinding())
}

// Native caller_refusals/tests.rs
// private_hits_expire_without_refreshing_and_each_coordinate_change_misses.
func TestCallerRefusalHitsExpireWithoutRefreshingAndCoordinateChangesMiss(t *testing.T) {
	cache := CallerRefusalsIn(t.TempDir())
	key := refusalFixtureKey()
	cache.Remember(key, "provider-not-root", 100)
	original, err := os.ReadFile(cache.path)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(cache.path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("cache mode = %v, %v", info, err)
	}
	if layer, ok := cache.Lookup(key, 101); !ok || layer != "provider-not-root" {
		t.Fatalf("hit = %q %v", layer, ok)
	}
	if again, _ := os.ReadFile(cache.path); !bytes.Equal(again, original) {
		t.Fatal("a hit extended the TTL")
	}
	if _, ok := cache.Lookup(key, 100+CallerRefusalTTLMs-1); !ok {
		t.Fatal("hit expired early")
	}
	if _, ok := cache.Lookup(key, 100+CallerRefusalTTLMs); ok {
		t.Fatal("hit outlived its TTL")
	}
	changed := refusalFixtureBinding()
	changed.PanePID = 21
	for _, other := range []CallerRefusalKey{
		BindingRefusalKey(core.DriverCodex, "thread", key.RuntimePID, refusalFixtureBinding()),
		BindingRefusalKey(core.DriverClaude, "other", key.RuntimePID, refusalFixtureBinding()),
		BindingRefusalKey(core.DriverClaude, "thread", nil, refusalFixtureBinding()),
		BindingRefusalKey(core.DriverClaude, "thread", key.RuntimePID, changed),
	} {
		if _, ok := cache.Lookup(other, 101); ok {
			t.Fatalf("changed coordinate %+v hit", other)
		}
	}
}

// Native bounded_entries_evict_oldest_and_prune_expired_on_next_refusal.
func TestCallerRefusalsEvictOldestAndPruneExpired(t *testing.T) {
	cache := CallerRefusalsIn(t.TempDir())
	var first CallerRefusalKey
	for i := range callerRefusalEntries + 1 {
		key := BindingRefusalKey(core.DriverClaude, "thread-"+string(rune('a'+i)), nil, refusalFixtureBinding())
		if i == 0 {
			first = key
		}
		cache.Remember(key, "binding", uint64(100+i))
	}
	if document, ok := cache.read(); !ok || len(document.Entries) != callerRefusalEntries {
		t.Fatalf("bounded document = %d entries, %v", len(document.Entries), ok)
	}
	if _, ok := cache.Lookup(first, 200); ok {
		t.Fatal("oldest entry was not evicted")
	}
	cache.Remember(refusalFixtureKey(), "budget", 100+CallerRefusalTTLMs+100)
	if document, ok := cache.read(); !ok || len(document.Entries) != 1 {
		t.Fatalf("expired entries survived: %d", len(document.Entries))
	}
}

// Native missing_corrupt_changed_oversized_and_nonregular_cache_are_misses.
func TestCallerRefusalCacheMissesOnBadDocuments(t *testing.T) {
	directory := t.TempDir()
	cache := CallerRefusalsIn(directory)
	key := refusalFixtureKey()
	if _, ok := cache.Lookup(key, 100); ok {
		t.Fatal("empty directory hit")
	}
	if _, err := os.Lstat(cache.path); !os.IsNotExist(err) {
		t.Fatal("a read created the cache")
	}
	cache.Remember(key, "binding", 100)
	exact, _ := os.ReadFile(cache.path)
	exact = append(exact, bytes.Repeat([]byte(" "), callerRefusalBytes-len(exact))...)
	if err := os.WriteFile(cache.path, exact, 0o600); err != nil {
		t.Fatal(err)
	}
	if layer, ok := cache.Lookup(key, 100); !ok || layer != "binding" {
		t.Fatalf("exact-size document = %q %v", layer, ok)
	}
	version1 := `{"version":1,"entries":[{"key":{"harness":"claude","session":"thread","runtime_pid":30,"binding":"binding","pane":"%1","pane_pid":20,"pane_incarnation":"pane-start","host":"tmux","server":"server","socket":"/tmp/test.sock","server_pid":10,"server_incarnation":"server-start"},"refused_at_ms":100,"layer":"binding"}]}`
	for _, body := range []string{string(append(exact, ' ')), "broken", version1, `{"version":3,"entries":[]}`} {
		if err := os.WriteFile(cache.path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, ok := cache.Lookup(key, 100); ok {
			t.Fatalf("bad document %.30q hit", body)
		}
	}
	_ = os.Remove(cache.path)
	target := filepath.Join(directory, "target")
	if err := os.WriteFile(target, []byte("preserve"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, cache.path); err != nil {
		t.Fatal(err)
	}
	if _, ok := cache.Lookup(key, 100); ok {
		t.Fatal("symlink was followed")
	}
	_ = os.Remove(cache.path)
	if out, err := exec.CommandContext(t.Context(), "/usr/bin/mkfifo", "-m", "600", cache.path).CombinedOutput(); err != nil {
		t.Fatalf("mkfifo: %v %s", err, out)
	}
	if _, ok := cache.Lookup(key, 100); ok {
		t.Fatal("FIFO hit")
	}
}

// Native version_2_binding_and_caller_hints_still_read_and_never_match_a_nested_key:
// a binding key's JSON is native's, and a nested key matches neither variant.
func TestCallerRefusalKeysKeepNativeJSONAndNestedKeysAreDistinct(t *testing.T) {
	written, err := json.Marshal(refusalFixtureKey())
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"harness":"claude","session":"thread","runtime_pid":30,"target":{"binding":{"binding":"binding","pane":"%1","pane_pid":20,"pane_incarnation":"pane-start","host":"tmux","server":"server","socket":"/tmp/test.sock","server_pid":10,"server_incarnation":"server-start"}}}`
	if string(written) != want {
		t.Fatalf("binding key JSON = %s", written)
	}
	cache := CallerRefusalsIn(t.TempDir())
	value := "f1"
	caller := CallerCoordinates{Host: "fake", Env: map[string]*string{"FAKE_PANE_ID": &value, "FAKE_SOCKET": nil}, Bindings: []core.BindingID{"a"}}
	pid := uint32(30)
	external := ExternalRefusalKey(core.DriverClaude, "thread", &pid, caller)
	cache.Remember(refusalFixtureKey(), "binding", 100)
	cache.Remember(external, "native-admission", 100)
	stored, _ := os.ReadFile(cache.path)
	if strings.Contains(string(stored), `"f1"`) {
		t.Fatalf("raw caller variable stored: %s", stored)
	}
	tmux, pane := "/tmp/test.sock,10,0", "%1"
	caller.Tmux, caller.Pane = &tmux, &pane
	binding := refusalFixtureBinding()
	for _, tmuxBinding := range []*core.Binding{nil, &binding} {
		if _, ok := cache.Lookup(NestedRefusalKey(core.DriverClaude, "thread", &pid, caller, tmuxBinding), 101); ok {
			t.Fatal("a nested key matched a binding or caller hint")
		}
	}
	if layer, ok := cache.Lookup(external, 101); !ok || layer != "native-admission" {
		t.Fatalf("external key = %q %v", layer, ok)
	}
}
