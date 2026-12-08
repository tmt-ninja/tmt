package skills

import (
	"os"
	"path/filepath"
	"testing"
)

// Native read_owners (tmt-adapters skill_installation/owned.rs :338-392): a
// system error is kept in the message; an entry that is not a regular file
// and a document of the wrong shape are the invalid registry.
func TestReadOwnersKeepsASystemErrorAsNative(t *testing.T) {
	root := t.TempDir()
	const invalid = "Invalid skill owner registry; preserve it for inspection."

	// The store's path runs through a regular file: symlink_metadata fails
	// with ENOTDIR, which is not NotFound.
	blocker := filepath.Join(root, "file")
	if err := os.WriteFile(blocker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(blocker, OwnersFile)
	if _, err := ReadOwners(blocker); err == nil ||
		err.Error() != "Could not read skill owner registry "+path+": Not a directory (os error 20)" {
		t.Errorf("system error = %v", err)
	}

	for name, prepare := range map[string]func(path string) error{
		"directory": func(path string) error { return os.Mkdir(path, 0700) },
		"link": func(path string) error {
			target := filepath.Join(filepath.Dir(path), "other.json")
			if err := os.WriteFile(target, []byte(`{"version":1,"skills":{}}`), 0600); err != nil {
				return err
			}
			return os.Symlink("other.json", path)
		},
		"malformed": func(path string) error { return os.WriteFile(path, []byte("{"), 0600) },
	} {
		global := filepath.Join(root, name)
		if err := os.Mkdir(global, 0700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(global, OwnersFile)
		if err := prepare(path); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadOwners(global); err == nil ||
			err.Error() != "Could not read skill owner registry "+path+": "+invalid {
			t.Errorf("%s = %v", name, err)
		}
	}

	absent := filepath.Join(root, "absent")
	if owners, err := ReadOwners(absent); err != nil || len(owners) != 0 {
		t.Errorf("absent registry = %v, %v", owners, err)
	}
}
