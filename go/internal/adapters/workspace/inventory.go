package workspace

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

var ErrSnapshotLimit = errors.New("Each workspace store permits at most 16 named snapshots; remove one first.")

type SnapshotEntry struct {
	Name         *string `json:"name"`
	Digest       string  `json:"digest"`
	CapturedAtMs uint64  `json:"capturedAtMs"`
	Generation   *string `json:"generation"`
	Panes        int     `json:"panes"`
	Agents       int     `json:"agents"`
	Protected    bool    `json:"protected"`
	Shrink       bool    `json:"shrink"`
}

// Inventory reads one exact socket's recovery entries in reverse publication
// order, followed by named entries. Every entry is decoded and verified.
func Inventory(root home.Root, socket string) ([]SnapshotEntry, error) {
	store, err := openSocketStore(root, socket)
	if errors.Is(err, fs.ErrNotExist) {
		return []SnapshotEntry{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer store.Close()
	return inventoryStore(store, func(name string, catalogue *Catalogue, entry *Generation) (SnapshotEntry, error) {
		var doc Document
		var err error
		if entry == nil {
			doc, err = acquireSnapshot(store, socket, name)
		} else {
			doc, err = acquireGeneration(store, socket, catalogue, *entry)
		}
		if err != nil {
			return SnapshotEntry{}, err
		}
		return inventoryEntry(doc, nil), nil
	})
}

func inventoryStore(store *os.File, read func(string, *Catalogue, *Generation) (SnapshotEntry, error)) ([]SnapshotEntry, error) {
	result := []SnapshotEntry{}
	names, err := manualNames(store)
	if err != nil {
		return nil, err
	}
	catalogue, err := readCatalogue(store)
	if err != nil {
		return nil, err
	}
	if catalogue != nil {
		for index := len(catalogue.Entries) - 1; index >= 0; index-- {
			entry := &catalogue.Entries[index]
			doc, err := read("auto-"+entry.ID[2:]+".json", catalogue, entry)
			if err != nil {
				return nil, err
			}
			result = append(result, doc)
		}
	} else {
		doc, err := read("latest.json", nil, nil)
		if err == nil {
			result = append(result, doc)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	for _, name := range names {
		doc, err := read("saved-"+name+".json", nil, nil)
		if errors.Is(err, fs.ErrNotExist) {
			continue // A concurrent removal is equivalent to absence.
		}
		if err != nil {
			return nil, err
		}
		doc.Name = &name
		result = append(result, doc)
	}
	return result, nil
}

func manualNames(store *os.File) ([]string, error) {
	entries, err := store.ReadDir(257)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(entries) > 256 {
		return nil, errors.New("Workspace directory exceeds the inventory bound.")
	}
	var names []string
	for _, entry := range entries {
		filename := entry.Name()
		if !utf8.ValidString(filename) {
			continue
		}
		withoutPrefix, prefixed := strings.CutPrefix(filename, "saved-")
		name, suffixed := strings.CutSuffix(withoutPrefix, ".json")
		if !prefixed || !suffixed {
			continue
		}
		if !validSnapshotName(name) {
			return nil, errors.New("Snapshot names require 1–64 lowercase ASCII letters, digits, underscores or hyphens, starting with a letter or digit; latest is reserved.")
		}
		names = append(names, name)
		if len(names) > maxNamedSnapshots {
			return nil, ErrSnapshotLimit
		}
	}
	sort.Strings(names)
	return names, nil
}

func inventoryEntry(doc Document, name *string) SnapshotEntry {
	entry := SnapshotEntry{Name: name, Digest: doc.Digest, CapturedAtMs: doc.Snapshot.CapturedAtMs,
		Panes: len(doc.Snapshot.Panes), Agents: doc.Snapshot.agentCount(), Protected: doc.Protected}
	if doc.Generation != nil {
		entry.Generation = &doc.Generation.ID
		entry.Shrink = doc.Generation.Shrink
	}
	return entry
}

// RecordedSockets returns bounded, advisory recovery choices. A decoded
// document must agree with the hashed directory key before it can name a socket.
func RecordedSockets(root home.Root) []string {
	directory, err := openWorkspaceDirectory(root)
	if err != nil {
		return nil
	}
	defer directory.Close()
	dirs, err := directory.ReadDir(256)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil
	}
	var result []string
	for _, child := range dirs {
		key := child.Name()
		if !validGenerationID("g:" + key) {
			continue
		}
		if socket := recordedSocket(directory, key); socket != "" {
			result = append(result, socket)
		}
	}
	sort.Strings(result)
	return result
}

func recordedSocket(directory *os.File, key string) string {
	store, err := openPrivateDirectory(directory, key)
	if err != nil {
		return ""
	}
	defer store.Close()
	catalogue, err := readCatalogue(store)
	var doc Document
	if err == nil && catalogue != nil {
		// Any generation names the socket, so a bad file does not hide the server.
		for _, entry := range slices.Backward(catalogue.Entries) {
			if doc, err = acquireGeneration(store, "", catalogue, entry); err == nil {
				break
			}
		}
	} else if err == nil {
		doc, err = acquireSnapshot(store, "", "latest.json")
	}
	socket := doc.Snapshot.Server.Socket
	if err != nil || digestHex([]byte(socket)) != key {
		return ""
	}
	return socket
}
