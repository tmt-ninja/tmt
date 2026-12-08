//go:build darwin || linux

package install

import (
	"os"
	"path/filepath"
	"testing"
)

// Native makes the missing ANCESTORS of an installation prefix with
// fs::create_dir_all, the process default mode (native_install
// publication.rs create_prefix_ancestors :491-506, called for the prefix's
// parent at :157-159); only the prefix itself and its lib, bin and root are
// made 0700 (directory :61-72, :160-165). A directory above a custom prefix
// is one other programs and users may have to traverse.
func TestMissingPrefixAncestorsTakeTheDefaultModeAsNative(t *testing.T) {
	base := t.TempDir()
	if err := os.Mkdir(filepath.Join(base, "reference"), 0755); err != nil {
		t.Fatal(err)
	}
	reference, err := os.Lstat(filepath.Join(base, "reference"))
	if err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(base, "apps", "tools")
	if err := createNativePrefixAncestors(parent); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(base, "apps"), parent} {
		info, err := os.Lstat(path)
		if err != nil || info.Mode().Perm() != reference.Mode().Perm() {
			t.Errorf("%s: %v %v, want %v", path, info.Mode(), err, reference.Mode())
		}
	}
}
