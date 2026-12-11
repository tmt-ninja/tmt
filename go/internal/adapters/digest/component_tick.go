package digest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const tickRecord = "tick.json"
const tickFileLimit = 256

var (
	ErrTickDirectory = errors.New("Digest directory must be private and not a symlink")
	ErrTickLock      = errors.New("Digest tick lock failed")
)

// ComponentTick owns one extension minute's lock and its pinned state directory.
type ComponentTick struct {
	root *os.Root
	dir  *os.File
	lock *os.File
}

// AcquireComponentTick returns nil without error if an earlier tick owns the lock.
func AcquireComponentTick(dataRoot string) (*ComponentTick, error) {
	root, dir, err := openTickDirectory(dataRoot)
	if err != nil {
		return nil, err
	}
	state := &ComponentTick{root: root, dir: dir}
	lock, err := sys.OpenEntryNoFollow(dir, "tick.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		state.Close()
		return nil, err
	}
	state.lock = lock
	held, err := sys.TryLockExclusive(lock)
	if err != nil {
		state.Close()
		return nil, fmt.Errorf("%w: %s", ErrTickLock, sys.FlockErrorText(err))
	}
	if !held {
		state.Close()
		return nil, nil
	}
	return state, nil
}

func openTickDirectory(dataRoot string) (*os.Root, *os.File, error) {
	name := filepath.Join(dataRoot, "digest")
	if err := os.MkdirAll(name, 0700); err != nil {
		return nil, nil, err
	}
	want, err := os.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if !want.IsDir() || want.Mode().Perm()&0077 != 0 {
		return nil, nil, ErrTickDirectory
	}
	root, err := os.OpenRoot(name)
	if err != nil {
		return nil, nil, err
	}
	dir, err := root.Open(".")
	if err != nil {
		_ = root.Close()
		return nil, nil, err
	}
	actual, err := dir.Stat()
	if err != nil || !os.SameFile(want, actual) || actual.Mode().Perm()&0077 != 0 {
		_ = dir.Close()
		_ = root.Close()
		return nil, nil, ErrTickDirectory
	}
	return root, dir, nil
}

func (t *ComponentTick) Close() {
	if t.lock != nil {
		_ = t.lock.Close()
	}
	_ = t.dir.Close()
	_ = t.root.Close()
}

// Record writes advisory liveness evidence. A failed record cannot affect scheduling.
func (t *ComponentTick) Record(at uint64) {
	const temporary = tickRecord + ".tmp"
	_ = sys.UnlinkEntry(t.dir, temporary, false)
	file, err := sys.OpenEntryNoFollow(t.dir, temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	_, writeErr := fmt.Fprintf(file, `{"version":1,"lastAtMs":%d}`, at)
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil || t.root.Rename(temporary, tickRecord) != nil {
		_ = sys.UnlinkEntry(t.dir, temporary, false)
	}
}

// ReadComponentTick returns advisory evidence from a small private regular file.
func ReadComponentTick(dataRoot string) *uint64 {
	file, err := sys.OpenReadOnlyNoFollow(filepath.Join(dataRoot, "digest", tickRecord))
	if err != nil {
		return nil
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(file, tickFileLimit+1))
	if err != nil || len(data) > tickFileLimit {
		return nil
	}
	var record struct {
		Version  int     `json:"version"`
		LastAtMs *uint64 `json:"lastAtMs"`
	}
	if json.Unmarshal(data, &record) != nil || record.Version != 1 || record.LastAtMs == nil ||
		!core.ValidJSSafeInteger(*record.LastAtMs) {
		return nil
	}
	return record.LastAtMs
}
