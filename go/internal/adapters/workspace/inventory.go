package workspace

import (
	"errors"
	"io"
	"io/fs"
	"os"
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
	result := []SnapshotEntry{}
	store, err := openSocketStore(root, socket)
	if errors.Is(err, fs.ErrNotExist) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	defer store.Close()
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
			doc, err := acquireGeneration(store, socket, catalogue, catalogue.Entries[index])
			if err != nil {
				return nil, err
			}
			result = append(result, inventoryEntry(doc, nil))
		}
	} else {
		doc, err := acquireSnapshot(store, socket, "latest.json")
		if err == nil {
			result = append(result, inventoryEntry(doc, nil))
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	for _, name := range names {
		doc, err := acquireSnapshot(store, socket, "saved-"+name+".json")
		if errors.Is(err, fs.ErrNotExist) {
			continue // A concurrent removal is equivalent to absence.
		}
		if err != nil {
			return nil, err
		}
		result = append(result, inventoryEntry(doc, &name))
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
