//go:build darwin || linux

package sys

import (
	"errors"
	"io/fs"
	"os"
	"sync"
	"testing"
)

func TestOpenEntryNoFollowLetsEveryCreatorOpenTheFile(t *testing.T) {
	for range 100 {
		dir, err := os.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		errs := make([]error, 10)
		for i := range errs {
			wg.Go(func() {
				file, err := OpenEntryNoFollow(dir, "lock", os.O_CREATE|os.O_RDWR, 0600)
				if err == nil {
					err = file.Close()
				}
				errs[i] = err
			})
		}
		wg.Wait()
		if err := errors.Join(append(errs, dir.Close())...); err != nil {
			t.Fatal(err)
		}
	}
}

func TestOpenEntryNoFollowReportsARemovedDirectory(t *testing.T) {
	path := t.TempDir()
	dir, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenEntryNoFollow(dir, "lock", os.O_CREATE|os.O_RDWR, 0600); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("open in a removed directory = %v", err)
	}
}
