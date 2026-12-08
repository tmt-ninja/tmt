//go:build darwin || linux

package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Native reads the Herdr configuration with fs::read and nothing else
// (setup/herdr_keys.rs read :161-167): a config.toml that carries an execute
// bit, ordinary on a mounted exFAT or Windows volume, is read, refreshed and
// cleaned like any other, and its candidate keeps the file's mode (:201).
// Ben's decision of 12-08: as native, no execute-bit check. Each path's own
// gate is held here on a private file; the commands are hosted.
func TestHerdrConfigWithAnExecuteBitIsHandledAsNative(t *testing.T) {
	block, err := herdrBackKeyBlock("/private/old/tmt")
	if err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	mode := func(path string) os.FileMode {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return info.Mode().Perm()
	}

	// install herdr: the first read, then the publication.
	path := write("config.toml", "a = 1\n")
	if body, err := readHerdrConfig(path); err != nil || string(body) != "a = 1\n" {
		t.Errorf("install's read: %q, %v", body, err)
	}
	if reason, err := publishHerdrKeys(path, []byte("a = 1\n"), []byte("a = 1\n"+block), func(string) string { return "" }); err != nil || reason != "" {
		t.Errorf("install's publication: %q, %v", reason, err)
	} else if body, _ := os.ReadFile(path); string(body) != "a = 1\n"+block || mode(path) != 0755 {
		t.Errorf("install's publication left %q mode %v", body, mode(path))
	}

	// the upgrade's refresh and uninstall's plan: both find the managed
	// configuration through managedHerdrConfig.
	managed := write("config.toml", "a = 1\n"+block)
	lookup := func(key string) (string, bool) {
		if key == "HERDR_CONFIG_PATH" {
			return managed, true
		}
		return "", false
	}
	if found, err := managedHerdrConfig(lookup); err != nil || found != managed {
		t.Errorf("refresh and uninstall plan: found %q, %v", found, err)
	}

	// uninstall: the removal of the one managed block.
	if removed, err := removeHerdrKeys(managed); err != nil || !removed {
		t.Errorf("uninstall's removal: %v, %v", removed, err)
	} else if body, _ := os.ReadFile(managed); strings.Contains(string(body), herdrKeyBegin) || mode(managed) != 0755 {
		t.Errorf("uninstall's removal left %q mode %v", body, mode(managed))
	}
}
