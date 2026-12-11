package config

import (
	"encoding/json"
	"strconv"
	"sync/atomic"
	"testing"
)

// A direct update applies to the latest document under the lock. Its read
// before the lock is only native's preflight for malformed input
// (config/document.rs update :349-354, one no-follow open): it never
// reports that the file changed, however a concurrent update's rename
// lands. Here one writer keeps renaming while readers keep taking the read
// a direct update takes before its lock; a read that compares two looks at
// the name refuses within a few hundred renames.
func TestDirectConfigUpdateReadBeforeTheLockNeverReportsAChange(t *testing.T) {
	root := privateRoot(t)
	files, err := Resolve(root, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := files.Path(Local)
	write(t, path, `{"keep":true}`)
	const renames, readers = 300, 3
	var done atomic.Bool
	failures := make(chan error, readers)
	for range readers {
		go func() {
			for !done.Load() {
				current, err := read(path)
				if err == nil {
					_, err = parse(path, Local, current.data)
				}
				if err != nil {
					failures <- err
					return
				}
			}
			failures <- nil
		}()
	}
	for i := range renames {
		if err := files.Update(t.Context(), Local, func(doc *Document) error {
			doc.Set("k"+strconv.Itoa(i), json.RawMessage("true"))
			return nil
		}); err != nil {
			done.Store(true)
			t.Fatal(err)
		}
	}
	done.Store(true)
	for range readers {
		if err := <-failures; err != nil {
			t.Fatalf("the read before the lock: %v", err)
		}
	}
}
