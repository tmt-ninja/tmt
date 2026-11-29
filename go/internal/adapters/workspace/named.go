package workspace

import (
	"errors"
	"io/fs"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

var ErrSnapshotExists = errors.New("That workspace snapshot name already exists.")
var ErrSnapshotBusy = errors.New("Workspace publication is busy; try again after it completes.")

const maxNamedSnapshots = 16

// SaveNamed publishes an immutable copy of latest.json under one explicit name.
func SaveNamed(root home.Root, socket, name string) (SnapshotEntry, error) {
	if !validSnapshotName(name) {
		return SnapshotEntry{}, ErrInvalidSelector
	}
	store, err := openPublicationStore(root, socket)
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
	if err := store.publishFile(destination, document.Bytes, publishImmutable); err != nil {
		return SnapshotEntry{}, err
	}
	return inventoryEntry(document, &name), nil
}

// RemoveNamed removes only the specified, decoded snapshot for this socket.
func RemoveNamed(root home.Root, socket, name string) error {
	if !validSnapshotName(name) {
		return ErrInvalidSelector
	}
	store, err := openPublicationStore(root, socket)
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
