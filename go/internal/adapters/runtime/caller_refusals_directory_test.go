package runtime

import (
	"os"
	"path/filepath"
	"testing"
)

// Native writes the refusal cache through private_file::replace, which
// creates the missing directory first (private_file.rs replace_with_sync), so
// the first refusal on a root without that directory is recorded. Go made no
// directory and silently recorded nothing. The directory takes the mode the
// hints file's takes here.
func TestCallerRefusalIsRecordedWhenItsDirectoryIsMissing(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "absent", "global")
	cache := CallerRefusalsIn(directory)
	key := refusalFixtureKey()
	cache.Remember(key, "provider-not-root", 100)
	if layer, ok := cache.Lookup(key, 101); !ok || layer != "provider-not-root" {
		t.Fatalf("the refusal was not recorded under a missing directory: %q %v", layer, ok)
	}
	if info, err := os.Stat(cache.path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("cache mode = %v, %v", info, err)
	}
	if info, err := os.Stat(directory); err != nil || info.Mode().Perm() != hintDirectoryMode {
		t.Fatalf("directory mode = %v, %v", info, err)
	}
}
