package workspace

import (
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

var ErrSnapshotExists = errors.New("That workspace snapshot name already exists.")
var ErrSnapshotBusy = errors.New("Workspace publication is busy; try again after it completes.")

const maxNamedSnapshots = 16

// SaveNamed publishes an immutable copy of latest.json under one explicit name.
func SaveNamed(root home.Root, socket, name string) (SnapshotEntry, error) {
	store, err := openNamedStore(root, socket, name)
	if err != nil {
		return SnapshotEntry{}, err
	}
	defer store.close()
	destination := "saved-" + name + ".json"
	if _, err := store.root.Lstat(destination); !errors.Is(err, fs.ErrNotExist) {
		if err != nil {
			return SnapshotEntry{}, err
		}
		return SnapshotEntry{}, ErrSnapshotExists
	}
	names, err := manualNames(store.directory)
	if err != nil {
		return SnapshotEntry{}, err
	}
	if len(names) >= maxNamedSnapshots {
		return SnapshotEntry{}, ErrSnapshotLimit
	}
	document, err := acquireSnapshot(store.directory, socket, "latest.json")
	if err != nil {
		return SnapshotEntry{}, err
	}
	if err := store.publishNamed(destination, document.Bytes); err != nil {
		return SnapshotEntry{}, err
	}
	return inventoryEntry(document, &name), nil
}

// RemoveNamed removes only the specified, decoded snapshot for this socket.
func RemoveNamed(root home.Root, socket, name string) error {
	store, err := openNamedStore(root, socket, name)
	if err != nil {
		return err
	}
	defer store.close()
	destination := "saved-" + name + ".json"
	if _, err := acquireSnapshot(store.directory, socket, destination); err != nil {
		return err
	}
	if err := store.root.Remove(destination); err != nil {
		return err
	}
	return store.directory.Sync()
}

type namedStore struct {
	directory *os.File
	root      *os.Root
	lock      *os.File
}

func openNamedStore(homeRoot home.Root, socket, name string) (_ *namedStore, err error) {
	if !validSnapshotName(name) {
		return nil, ErrInvalidSelector
	}
	store := &namedStore{}
	defer func() {
		if err != nil {
			store.close()
		}
	}()
	store.directory, err = openSocketStore(homeRoot, socket)
	if err != nil {
		return nil, err
	}
	// Bind the mutation root to the same private directory verified by
	// openSocketStore, even if the pathname was replaced in between.
	store.root, err = os.OpenRoot(filepath.Join(homeRoot.Dir, "workspace", digestHex([]byte(socket))))
	if err != nil {
		return nil, err
	}
	pinned, err := store.directory.Stat()
	if err != nil {
		return nil, err
	}
	resolved, err := store.root.Stat(".")
	if err != nil {
		return nil, err
	}
	if !os.SameFile(pinned, resolved) {
		return nil, errPrivateDirectory
	}
	store.lock, err = sys.OpenEntryNoFollow(store.directory, "publication.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	info, err := store.lock.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || !privateOwned(info) {
		return nil, errors.New("Publication lock is not a private regular file.")
	}
	locked, err := sys.TryLockExclusive(store.lock)
	if err != nil {
		return nil, err
	}
	if !locked {
		return nil, ErrSnapshotBusy
	}
	return store, nil
}

func (s *namedStore) close() {
	if s.lock != nil {
		_ = s.lock.Close()
	}
	if s.root != nil {
		_ = s.root.Close()
	}
	if s.directory != nil {
		_ = s.directory.Close()
	}
}

func (s *namedStore) publishNamed(destination string, data []byte) error {
	staging := "." + destination + "." + rand.Text() + ".tmp"
	file, err := sys.OpenEntryNoFollow(s.directory, staging, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer s.root.Remove(staging)
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	if err := s.root.Link(staging, destination); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return ErrSnapshotExists
		}
		return err
	}
	if err := s.root.Remove(staging); err != nil {
		return err
	}
	return s.directory.Sync()
}
