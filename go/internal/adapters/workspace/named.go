package workspace

import (
	"errors"
	"io/fs"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

var ErrSnapshotExists = errors.New("That workspace snapshot name already exists.")
var ErrSnapshotBusy = errors.New("Workspace publication is busy; try again after it completes.")

const maxNamedSnapshots = 16

type namedReader func(*os.File, string) (SnapshotEntry, []byte, error)

func socketNamedReader(socket string) namedReader {
	return func(store *os.File, filename string) (SnapshotEntry, []byte, error) {
		doc, err := acquireSnapshot(store, socket, filename)
		return inventoryEntry(doc, nil), doc.Bytes, err
	}
}

func builtinNamedReader(store *os.File, filename string) (SnapshotEntry, []byte, error) {
	doc, err := readBuiltinDocument(store, filename)
	return doc.entry, doc.bytes, err
}

// SaveNamed publishes an immutable copy of latest.json under one explicit name.
func SaveNamed(root home.Root, socket, name string) (SnapshotEntry, error) {
	if socket == "" {
		return SnapshotEntry{}, ErrInvalidSelector
	}
	return saveNamed(root, digestHex([]byte(socket)), name, socketNamedReader(socket))
}

func SaveBuiltinNamed(root home.Root, name string) (SnapshotEntry, error) {
	return saveNamed(root, builtinStoreKey, name, builtinNamedReader)
}

func saveNamed(root home.Root, key, name string, read namedReader) (SnapshotEntry, error) {
	if !validSnapshotName(name) {
		return SnapshotEntry{}, ErrInvalidSelector
	}
	store, err := awaitPublicationKey(root, key)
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
	entry, body, err := read(store.directory, "latest.json")
	if err != nil {
		return SnapshotEntry{}, err
	}
	if err := store.publishFile(destination, body, publishImmutable); err != nil {
		return SnapshotEntry{}, err
	}
	entry.Name = &name
	return entry, nil
}

// RemoveNamed removes only the specified, decoded snapshot for this socket.
func RemoveNamed(root home.Root, socket, name string) error {
	if socket == "" {
		return ErrInvalidSelector
	}
	return removeNamed(root, digestHex([]byte(socket)), name, socketNamedReader(socket))
}

func RemoveBuiltinNamed(root home.Root, name string) error {
	return removeNamed(root, builtinStoreKey, name, builtinNamedReader)
}

func removeNamed(root home.Root, key, name string, read namedReader) error {
	if !validSnapshotName(name) {
		return ErrInvalidSelector
	}
	store, err := awaitPublicationKey(root, key)
	if err != nil {
		return err
	}
	defer store.close()
	destination := "saved-" + name + ".json"
	if _, _, err := read(store.directory, destination); err != nil {
		return err
	}
	if err := store.root.Remove(destination); err != nil {
		return err
	}
	return store.directory.Sync()
}
