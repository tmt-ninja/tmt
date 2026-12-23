//go:build darwin || linux

package sys

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// Several first users of a lock file create it at the same moment. macOS
// answers some of them ENOENT although the entry exists.
func TestOpenEntryNoFollowCreatesOneEntryForSeveralCallers(t *testing.T) {
	root := t.TempDir()
	for i := range 200 {
		dir := filepath.Join(root, string(rune('a'+i%26))+string(rune('a'+i/26)))
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		var wait sync.WaitGroup
		for range 6 {
			wait.Go(func() {
				handle, err := os.Open(dir)
				if err != nil {
					t.Error(err)
					return
				}
				defer handle.Close()
				file, err := OpenEntryNoFollow(handle, "lock", os.O_CREATE|os.O_RDWR, 0600)
				if err != nil {
					t.Error(err)
					return
				}
				_ = file.Close()
			})
		}
		wait.Wait()
	}
}

func TestOpenEntryNoFollowReportsARemovedDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	handle, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenEntryNoFollow(handle, "lock", os.O_CREATE|os.O_RDWR, 0600); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("open in a removed directory: %v", err)
	}
}
