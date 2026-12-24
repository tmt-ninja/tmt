package workspace

import (
	"crypto/sha256"
	json "encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	maxDocumentBytes = 1024 * 1024
	maxReadEntries   = 35 // v1 history predating the six-generation writer limit.
	maxPanes         = 1024
)

var errCatalogue = errors.New("Malformed or unsupported workspace generations.")
var errPrivateDirectory = errors.New("Workspace directory must be private and owned.")

type Generation struct {
	ID           string `json:"id"`
	CapturedAtMs uint64 `json:"capturedAtMs"`
	Panes        uint16 `json:"panes"`
	Agents       uint16 `json:"agents"`
	Shrink       bool   `json:"shrink"`
	// unreadable says that a save found its file damaged or missing.
	unreadable bool
}

// Catalogue keeps durable publication order, including across wall-clock rollback.
type Catalogue struct {
	Entries   []Generation
	Protected *string
	// Rebuilt says that the index is damaged and that this one was made from
	// the saved files.
	Rebuilt bool
}

// Find selects one committed generation. It never substitutes another generation.
func (c Catalogue) Find(id string) (Generation, bool) {
	for _, entry := range c.Entries {
		if entry.ID == id {
			return entry, true
		}
	}
	return Generation{}, false
}

// Preferred chooses the newest agent-bearing generation, with the protected
// agent-bearing baseline preferred when the newest one is a shrink.
func (c Catalogue) Preferred() (Generation, bool) {
	for index := len(c.Entries) - 1; index >= 0; index-- {
		entry := c.Entries[index]
		if entry.Agents == 0 {
			continue
		}
		if entry.Shrink && c.Protected != nil {
			if protected, found := c.Find(*c.Protected); found && protected.Agents > 0 {
				return protected, true
			}
		}
		return entry, true
	}
	return Generation{}, false
}

func (c Catalogue) newestWithAgents() (Generation, bool) {
	for _, entry := range slices.Backward(c.Entries) {
		if entry.Agents != 0 {
			return entry, true
		}
	}
	return Generation{}, false
}

// defaults are the generations a choice without a selector may use, in order:
// the preferred one, then every other one with agents, newest first. A bad file
// must not hide the good ones that were kept beside it.
func (c Catalogue) defaults() []Generation {
	first, found := c.Preferred()
	if !found {
		return c.Entries[len(c.Entries)-1:]
	}
	result := []Generation{first}
	for _, entry := range slices.Backward(c.Entries) {
		if entry.Agents != 0 && entry.ID != first.ID {
			result = append(result, entry)
		}
	}
	return result
}

// acquireDefault reads the first readable default, and names the preferred one
// when that is another. With none it answers why the preferred one failed.
func acquireDefault[D any](c Catalogue, read func(Generation) (D, error)) (document D, unreadable *Generation, _ error) {
	entries := c.defaults()
	var first error
	for i, entry := range entries {
		found, err := read(entry)
		if err == nil {
			if i != 0 {
				unreadable = &entries[0]
			}
			return found, unreadable, nil
		}
		if first == nil {
			first = err
		}
	}
	return document, nil, first
}

// ReadCatalogue acquires the committed index for an exact socket. Only an
// absent store or index yields nil. A damaged index is made again from the
// saved files that can be read; without any it is an error.
func ReadCatalogue(root home.Root, socket string) (*Catalogue, error) {
	store, err := openSocketStore(root, socket)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer store.Close()
	return readCatalogue(store)
}

func openSocketStore(root home.Root, socket string) (*os.File, error) {
	if socket == "" {
		return nil, errCatalogue
	}
	return openStoreKey(root, digestHex([]byte(socket)))
}

func openStoreKey(root home.Root, key string) (*os.File, error) {
	directory, err := openWorkspaceDirectory(root)
	if err != nil {
		return nil, err
	}
	defer directory.Close()
	return openPrivateDirectory(directory, key)
}

func openWorkspaceDirectory(root home.Root) (*os.File, error) {
	dataRoot, err := os.OpenRoot(root.Dir)
	if err != nil {
		return nil, err
	}
	defer dataRoot.Close()
	base, err := dataRoot.Open(".")
	if err != nil {
		return nil, err
	}
	defer base.Close()
	return openPrivateDirectory(base, "workspace")
}

func readCatalogue(store *os.File) (*Catalogue, error) {
	data, err := readPrivateDocument(store, indexFile, errCatalogue)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	catalogue, err := decodeCatalogue(data)
	if err != nil && otherVersion(data) {
		return nil, ErrOtherVersion
	}
	if err != nil {
		return rebuildCatalogue(store)
	}
	return catalogue, nil
}

func readPrivateDocument(store *os.File, name string, invalid error) ([]byte, error) {
	return readBoundedWorkspaceFile(store, name, maxDocumentBytes, invalid)
}

func readBoundedWorkspaceFile(store *os.File, name string, limit int64, invalid error) ([]byte, error) {
	file, err := sys.OpenEntryNoFollow(store, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || !privateOwned(info) {
		return nil, invalid
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, invalid
	}
	return data, nil
}

func openPrivateDirectory(parent *os.File, name string) (*os.File, error) {
	directory, err := sys.OpenEntryNoFollow(parent, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	info, err := directory.Stat()
	if err == nil && info.IsDir() && privateOwned(info) {
		return directory, nil
	}
	_ = directory.Close()
	if err != nil {
		return nil, err
	}
	return nil, errPrivateDirectory
}

func privateOwned(info fs.FileInfo) bool {
	return sys.FileOwnedByEffectiveUser(info) && info.Mode().Perm()&0077 == 0
}

func decodeCatalogue(data []byte) (*Catalogue, error) {
	var wire struct {
		Version   uint64  `json:"version"`
		Protected *string `json:"protected"`
		Entries   []struct {
			ID           string  `json:"id"`
			CapturedAtMs *uint64 `json:"capturedAtMs"`
			Panes        *uint16 `json:"panes"`
			Agents       *uint16 `json:"agents"`
			Shrink       *bool   `json:"shrink"`
		} `json:"entries"`
	}
	if len(data) > maxDocumentBytes {
		return nil, errCatalogue
	}
	data, err := editableDocument(data, errCatalogue)
	if err != nil {
		return nil, err
	}
	if json.Unmarshal(data, &wire, json.RejectUnknownMembers(true)) != nil ||
		wire.Version != 1 || len(wire.Entries) == 0 || len(wire.Entries) > maxReadEntries {
		return nil, errCatalogue
	}
	catalogue := &Catalogue{Protected: wire.Protected, Entries: make([]Generation, 0, len(wire.Entries))}
	seen := make(map[string]struct{}, len(wire.Entries))
	for _, entry := range wire.Entries {
		if !validGenerationID(entry.ID) || entry.CapturedAtMs == nil || !core.ValidJSSafeInteger(*entry.CapturedAtMs) ||
			entry.Panes == nil || *entry.Panes > maxPanes || entry.Agents == nil || *entry.Agents > *entry.Panes || entry.Shrink == nil {
			return nil, errCatalogue
		}
		if _, exists := seen[entry.ID]; exists {
			return nil, errCatalogue
		}
		seen[entry.ID] = struct{}{}
		catalogue.Entries = append(catalogue.Entries, Generation{ID: entry.ID,
			CapturedAtMs: *entry.CapturedAtMs, Panes: *entry.Panes, Agents: *entry.Agents, Shrink: *entry.Shrink})
	}
	if catalogue.Protected != nil {
		if _, found := seen[*catalogue.Protected]; !found {
			return nil, errCatalogue
		}
	}
	return catalogue, nil
}

func validGenerationID(id string) bool {
	digest, ok := strings.CutPrefix(id, "g:")
	if !ok || len(digest) != sha256.Size*2 {
		return false
	}
	for i := range len(digest) {
		ch := digest[i]
		if !(ch >= '0' && ch <= '9' || ch >= 'a' && ch <= 'f') {
			return false
		}
	}
	return true
}
