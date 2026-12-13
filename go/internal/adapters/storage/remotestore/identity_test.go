package remotestore

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

func TestMachineSeedRefusesUnsafeOrInvalidExistingFilesWithoutReplacement(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		n          int
		mode       os.FileMode
	}{
		{"short", "REMOTE_KEY_INVALID", 31, 0600}, {"long", "REMOTE_KEY_INVALID", 33, 0600}, {"public", "REMOTE_STATE_UNSAFE", 32, 0644}, {"symlink", "REMOTE_STATE_UNSAFE", 32, 0600},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "remote")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			key := filepath.Join(dir, "machine.key")
			target := key
			if tc.name == "symlink" {
				target = filepath.Join(root, "other")
				if err := os.Symlink(target, key); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(target, make([]byte, tc.n), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(target, tc.mode); err != nil {
				t.Fatal(err)
			}
			before, err := os.Lstat(key)
			if err != nil {
				t.Fatal(err)
			}
			err = WithDoor(t.Context(), root, nil, func(*Store, MachineKey, *os.File) error { t.Fatal("admitted unsafe key"); return nil })
			var e *remoteprotocol.Error
			if !errors.As(err, &e) || e.Code != tc.code {
				t.Fatalf("refusal %v", err)
			}
			after, err := os.Lstat(key)
			if err != nil || !os.SameFile(before, after) {
				t.Fatal("replaced key")
			}
			b, err := os.ReadFile(target)
			if err != nil || string(b) != string(make([]byte, tc.n)) {
				t.Fatal("changed key")
			}
			if _, err := os.Stat(filepath.Join(dir, "remote.db")); !os.IsNotExist(err) {
				t.Fatal("opened DB before key admission")
			}
		})
	}
}
