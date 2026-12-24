package workspace

import (
	"cmp"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

// One file that cannot be read stops neither a save nor a restore. Nothing is
// deleted for it: a generation keeps its file and its place in the index, and a
// file that a save has to write again is first renamed.

const indexFile, latestFile = "generations.json", "latest.json"

// setAsideMark is in the name of a damaged file that a save replaced.
const setAsideMark = ".damaged-"

func (g Generation) file() string { return "auto-" + g.ID[2:] + ".json" }

// ErrOtherVersion refuses files that another version of TMT wrote. They are not
// damaged, so nothing is renamed or written beside them.
var ErrOtherVersion = errors.New("Another version of TMT wrote these saved workspaces. Nothing was changed; upgrade TMT to use them.")

func otherVersion(data []byte) bool {
	var document struct {
		Version *float64 `json:"version"`
	}
	return json.Unmarshal(data, &document) == nil && document.Version != nil && *document.Version != 1
}

// intact says whether the file still holds the bytes that its name promises.
func (g Generation) intact(store *os.File) bool {
	data, err := readPrivateDocument(store, g.file(), errSnapshot)
	return err == nil && "g:"+digestHex(data) == g.ID
}

// newestReadable is the last generation that can be read. Damaged says that a
// later one cannot.
func newestReadable[D any](c *Catalogue, read func(Generation) (D, error)) (document *D, damaged bool) {
	for _, entry := range slices.Backward(c.Entries) {
		if found, err := read(entry); err == nil {
			return &found, damaged
		}
		damaged = true
	}
	return nil, damaged
}

// checkRetained marks the generations that cannot be read, so that they take no
// place from a good one, and moves the protection off one of them. It answers
// whether the protected generation could be read.
func (s *publicationStore) checkRetained(c *Catalogue) (protected bool) {
	for i := range c.Entries {
		c.Entries[i].unreadable = !c.Entries[i].intact(s.directory)
	}
	if c.Protected == nil {
		return true
	}
	if entry, found := c.Find(*c.Protected); found && !entry.unreadable {
		return true
	}
	c.Protected = nil
	var best Generation
	for _, entry := range c.Entries {
		if !entry.unreadable && (best.ID == "" || !entry.Shrink || best.Shrink && entry.Agents >= best.Agents) {
			best = entry
		}
	}
	if best.ID != "" {
		c.Protected = &best.ID
	}
	return false
}

// setAside renames a damaged file, so that a save can write a new one. The name
// has the digest, so only a file with the same bytes can be replaced. A file that
// may not be read has none and takes a free name.
func (s *publicationStore) setAside(name string) error {
	if data, err := readPrivateDocument(s.directory, name, errSnapshot); err == nil {
		return s.root.Rename(name, name+setAsideMark+digestHex(data)[:12])
	}
	for number := 1; ; number++ {
		free := fmt.Sprintf("%s%sunread-%d", name, setAsideMark, number)
		if _, err := s.root.Lstat(free); errors.Is(err, fs.ErrNotExist) {
			return s.root.Rename(name, free)
		} else if err != nil {
			return err
		}
	}
}

// rebuildCatalogue makes an index again from the saved files, in the order of
// their time. The list of owed members decides which one is protected.
func rebuildCatalogue(store *os.File) (*Catalogue, error) {
	names, err := storeNames(store)
	if err != nil {
		return nil, err
	}
	catalogue := &Catalogue{Rebuilt: true}
	members := make(map[string]map[string]bool)
	for _, name := range names {
		digest, auto := strings.CutPrefix(name, "auto-")
		digest, suffixed := strings.CutSuffix(digest, ".json")
		id := "g:" + digest
		if !auto || !suffixed || !validGenerationID(id) {
			continue
		}
		data, err := readPrivateDocument(store, name, errSnapshot)
		if err != nil || digestHex(data) != digest {
			continue
		}
		entry := Generation{ID: id}
		var identities []SnapshotIdentity
		if saved, err := DecodeSnapshot(data); err == nil {
			entry.CapturedAtMs, entry.Panes, entry.Agents = saved.CapturedAtMs, uint16(len(saved.Panes)), uint16(saved.agentCount())
			identities = saved.owedIdentities()
		} else if saved, err := DecodeBuiltin(data); err == nil {
			entry.CapturedAtMs, entry.Panes, entry.Agents = saved.CapturedAtMs, uint16(len(saved.Members)), uint16(saved.agents())
			identities = saved.owedIdentities()
		} else {
			continue
		}
		members[id] = make(map[string]bool)
		for _, member := range identities {
			members[id][member.ID] = true
		}
		catalogue.Entries = append(catalogue.Entries, entry)
	}
	if len(catalogue.Entries) == 0 {
		return nil, errCatalogue
	}
	slices.SortFunc(catalogue.Entries, func(a, b Generation) int {
		return cmp.Or(cmp.Compare(a.CapturedAtMs, b.CapturedAtMs), strings.Compare(a.ID, b.ID))
	})

	var owed []string
	generation, seenAt := "", uint64(0)
	if list, err := readOwed(store, tmuxOwed("")); err == nil {
		owed, generation, seenAt = list.started(), list.generation, list.newest()
	} else if list, err := readOwed(store, builtinOwed); err == nil {
		owed, generation, seenAt = list.started(), list.generation, list.newest()
	}
	best, bestHeld := 0, -1
	for i, entry := range catalogue.Entries {
		held := 0
		for _, id := range owed {
			if members[entry.ID][id] {
				held++
			}
		}
		if held > bestHeld || held == bestHeld && (held == len(owed) && len(owed) != 0 || entry.Agents >= catalogue.Entries[best].Agents) {
			best, bestHeld = i, held
		}
	}
	for i := range catalogue.Entries {
		catalogue.Entries[i].Shrink = i > best
	}
	protected := catalogue.Entries[best].ID
	catalogue.Protected = &protected
	if _, found := catalogue.Find(generation); generation != "" && !found {
		// The list has taken this one in and its file is damaged too. Without its
		// place the older ones would put back who was taken out before it.
		at := slices.IndexFunc(catalogue.Entries, func(entry Generation) bool { return entry.CapturedAtMs > seenAt })
		if at < 0 {
			at = len(catalogue.Entries)
		}
		catalogue.Entries = slices.Insert(catalogue.Entries, at, Generation{ID: generation, CapturedAtMs: seenAt, unreadable: true})
	}
	return catalogue, nil
}

// started are the members that a restore starts.
func (l owedList[S]) started() (ids []string) {
	for _, piece := range l.pieces {
		for _, member := range piece.saved.owedIdentities() {
			if !piece.doubted {
				ids = append(ids, member.ID)
			}
		}
	}
	return ids
}

func (l owedList[S]) newest() (at uint64) {
	for _, piece := range l.pieces {
		at = max(at, piece.saved.savedAt())
	}
	return at
}

func storeNames(store *os.File) ([]string, error) {
	if _, err := store.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	entries, err := store.ReadDir(257)
	if len(entries) > 256 {
		// A part of them would make a store look poorer than it is.
		return nil, errors.New("Too many files among the saved workspaces.")
	}
	if _, seekErr := store.Seek(0, io.SeekStart); err == nil || errors.Is(err, io.EOF) {
		err = seekErr
	}
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names, nil
}

// DamagedFile is a file of a saved workspace that TMT keeps and cannot use.
type DamagedFile struct {
	File string `json:"file"`
	// Problem is unreadable, missing or otherVersion.
	Problem string `json:"problem"`
	// CapturedAtMs and Agents are what the index knows about it.
	CapturedAtMs *uint64 `json:"capturedAtMs,omitempty"`
	Agents       *uint16 `json:"agents,omitempty"`
}

// DamagedFiles names every file of one store that cannot be used. Host is tmux
// or pty.
func DamagedFiles(root home.Root, host, socket string) []DamagedFile {
	if host == "tmux" {
		return damagedInStore(root, digestHex([]byte(socket)), socket)
	}
	return damagedInStore(root, builtinStoreKey, "")
}

func damagedInStore(root home.Root, key, socket string) []DamagedFile {
	store, err := openStoreKey(root, key)
	if err != nil {
		return nil
	}
	defer store.Close()
	names, err := storeNames(store)
	if err != nil {
		return nil
	}
	slices.Sort(names)
	var damaged []DamagedFile
	add := func(name, problem string, entry *Generation) {
		file := DamagedFile{File: filepath.Join(root.Dir, "workspace", key, name), Problem: problem}
		if entry != nil && entry.Panes != 0 {
			file.CapturedAtMs, file.Agents = &entry.CapturedAtMs, &entry.Agents
		}
		damaged = append(damaged, file)
	}
	readable := func(name string) bool {
		if key == builtinStoreKey {
			_, err := readBuiltinDocument(store, name)
			return err == nil
		}
		_, err := acquireSnapshot(store, socket, name)
		return err == nil
	}
	catalogue, indexErr := readCatalogue(store)
	committed := func(entry Generation) bool {
		if key == builtinStoreKey {
			_, err := readBuiltinSelection(store, entry.file(), catalogue, &entry)
			return err == nil
		}
		_, err := acquireGeneration(store, socket, catalogue, entry)
		return err == nil
	}
	if errors.Is(indexErr, ErrOtherVersion) {
		add(indexFile, "otherVersion", nil)
	} else if indexErr != nil || catalogue != nil && catalogue.Rebuilt {
		add(indexFile, "unreadable", nil)
	}
	known := make(map[string]bool)
	if catalogue != nil {
		for _, entry := range catalogue.Entries {
			known[entry.file()] = true
			switch {
			case !slices.Contains(names, entry.file()):
				add(entry.file(), "missing", &entry)
			case !committed(entry):
				add(entry.file(), "unreadable", &entry)
			}
		}
	}
	for _, name := range names {
		digest, auto := strings.CutPrefix(strings.TrimSuffix(name, ".json"), "auto-")
		auto = auto && validGenerationID("g:"+digest) && strings.HasSuffix(name, ".json")
		manual := strings.HasPrefix(name, "saved-") && strings.HasSuffix(name, ".json")
		switch {
		case known[name]:
		case strings.Contains(name, setAsideMark),
			auto && !(Generation{ID: "g:" + digest}).intact(store),
			(name == latestFile || manual) && !readable(name):
			add(name, "unreadable", nil)
		}
	}
	return damaged
}

// UnnamedStores are the folders of tmux servers whose saved files are all
// damaged, so that nothing says which server they belong to.
func UnnamedStores(root home.Root) (folders []string) {
	directory, err := openWorkspaceDirectory(root)
	if err != nil {
		return nil
	}
	defer directory.Close()
	names, err := storeNames(directory)
	if err != nil {
		return nil
	}
	slices.Sort(names)
	for _, key := range names {
		if validGenerationID("g:"+key) && recordedSocket(directory, key) == "" && len(damagedInStore(root, key, "")) != 0 {
			folders = append(folders, filepath.Join(root.Dir, "workspace", key))
		}
	}
	return folders
}
