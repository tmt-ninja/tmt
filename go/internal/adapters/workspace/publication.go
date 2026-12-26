package workspace

import (
	"bytes"
	"context"
	"crypto/rand"
	json "encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Automatic history: the newest generations, then the fullest one of each
// recent hour and day that has any, and the protected baseline. The sum stays
// within maxReadEntries, so every released reader accepts the index.
const (
	recentGenerations = 5
	hourlyGenerations = 12
	dailyGenerations  = 7
	hourMs            = 60 * 60 * 1000
	// damagedGenerations stay in the index beside them, so that a repaired file
	// counts again.
	damagedGenerations = 10
)

// PublishRecorded commits a new capture to an existing socket store. The
// authoritative catalogue moves only after its immutable bytes are durable.
func PublishRecorded(root home.Root, snapshot Snapshot) (bool, error) {
	socket := snapshot.Server.Socket
	store, err := openPublicationStore(root, socket)
	if err != nil {
		return false, err
	}
	defer store.close()
	previous, catalogue, err := store.previous(socket)
	if err != nil {
		return false, err
	}
	return store.commitCapture(snapshot, previous, catalogue)
}

func (store *publicationStore) commitCapture(snapshot Snapshot, previous *Document, catalogue *Catalogue) (bool, error) {
	socket := snapshot.Server.Socket
	snapshot.Listed = true
	body, err := EncodeSnapshot(snapshot)
	if err != nil {
		return false, err
	}
	if previous != nil && !store.damaged() {
		sameCapture := previous.Snapshot
		sameCapture.CapturedAtMs, sameCapture.Listed = snapshot.CapturedAtMs, true
		old, err := EncodeSnapshot(sameCapture)
		if err != nil {
			return false, err
		}
		if bytes.Equal(old, body) {
			repairOwed(store, catalogue, tmuxOwed(socket))
			return false, nil
		}
	}
	if catalogue != nil {
		// Only a changed snapshot's publication reads the retained
		// generations, so an unchanged capture spends none of its budget on them.
		store.checkRetained(catalogue)
	}
	if catalogue == nil {
		catalogue = &Catalogue{}
		if previous != nil {
			entry, err := store.retain(previous.Bytes, previous.Snapshot.CapturedAtMs, len(previous.Snapshot.Panes), previous.Snapshot.agentCount())
			if err != nil {
				return false, err
			}
			catalogue.appendJudged(entry, false)
		}
	}
	entry, err := store.retain(body, snapshot.CapturedAtMs, len(snapshot.Panes), snapshot.agentCount())
	if err != nil {
		return false, err
	}
	owed, _, _ := loadOwed(store.directory, catalogue, tmuxOwed(socket))
	catalogue.appendJudged(entry, owed.misses(snapshot))
	published, err := store.commitGeneration(catalogue, body, func(name string) (string, error) {
		document, err := acquireSnapshot(store.directory, socket, name)
		return document.Digest, err
	})
	if published {
		// The generation is safe. When the list cannot follow, the next reader
		// takes the generation in.
		owed.take(snapshot, entry.ID)
		_ = store.writeOwed(owed.wire(tmuxOwed(socket)))
	}
	return published, err
}

// repairOwed writes a list that an earlier save could not write.
func repairOwed[S savedCapture[S]](store *publicationStore, catalogue *Catalogue, codec owedCodec[S]) {
	if list, stale, _ := loadOwed(store.directory, catalogue, codec); stale && list.generation != "" {
		_ = store.writeOwed(list.wire(codec))
	}
}

// keepNamesWithin bounds the wait for another writer of the same store.
const keepNamesWithin = time.Second

// KeepRecordedNames writes the members that only a binding still connects to
// their saved panes into a new generation, before that binding is detached. The
// new generation follows the one a restore opens and takes over its protection;
// the older one stays. Without such a pane it writes nothing.
func KeepRecordedNames(ctx context.Context, root home.Root, socket string) error {
	unnamed := func(document Document, err error) (Document, int, error) {
		if err != nil {
			return document, 0, nil // No readable saved workspace could hold the names.
		}
		found, err := document.Snapshot.nameRecordedPanes(root)
		return document, found, err
	}
	if _, found, err := unnamed(acquire(root, socket, "", "")); err != nil || found == 0 {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, keepNamesWithin)
	defer cancel()
	store, err := waitPublicationKey(ctx, root, digestHex([]byte(socket)))
	if err != nil {
		return err
	}
	defer store.close()
	// Read again under the lock: another command may have written the names.
	document, found, err := unnamed(acquire(root, socket, "", ""))
	if err != nil || found == 0 {
		return err
	}
	_, catalogue, err := store.previous(socket)
	if err != nil {
		return err
	}
	if catalogue == nil {
		original, err := acquire(root, socket, "", "")
		if err != nil {
			return err
		}
		_, err = store.commitCapture(document.Snapshot, &original, nil)
		return err
	}
	store.checkRetained(catalogue)
	body, err := EncodeSnapshot(document.Snapshot)
	if err != nil {
		return err
	}
	entry, err := store.retain(body, document.Snapshot.CapturedAtMs, len(document.Snapshot.Panes), document.Snapshot.agentCount())
	if err != nil {
		return err
	}
	owed, _, _ := loadOwed(store.directory, catalogue, tmuxOwed(socket))
	if !catalogue.follow(document.Generation.ID, entry) {
		return nil
	}
	// Their bindings say that nobody took them out.
	if owed.add(document.Snapshot, func(member SnapshotIdentity) bool {
		return member.Unverified != nil && *member.Unverified == paneUnnamed
	}) {
		if err := store.writeOwed(owed.wire(tmuxOwed(socket))); err != nil {
			return err
		}
	}
	if err := store.commitCatalogue(catalogue); err != nil {
		return err
	}
	if last := catalogue.Entries[len(catalogue.Entries)-1]; last.ID != entry.ID {
		return nil // A later save of this socket stays the latest one.
	}
	return store.publishLatest(body)
}

// follow puts a generation right behind the one it completes, with the same
// judgement. The ordinary retention applies from the next capture on.
func (c *Catalogue) follow(original string, entry Generation) bool {
	index := slices.IndexFunc(c.Entries, func(e Generation) bool { return e.ID == original })
	if _, exists := c.Find(entry.ID); exists || index < 0 {
		return false
	}
	entry.Shrink = c.Entries[index].Shrink
	if c.Protected != nil && *c.Protected == original {
		c.Protected = &entry.ID
	}
	c.Entries = slices.Insert(c.Entries, index+1, entry)
	return true
}

// AcceptRestoredGeneration moves the protected generation only if an explicit
// successful restore observed the same baseline as the current writer.
func AcceptRestoredGeneration(root home.Root, socket, selected string, expectedProtected *string) (bool, error) {
	return acceptRestored(root, digestHex([]byte(socket)), selected, expectedProtected)
}

// publicationWait is how long a command waits for a capture that holds the
// lock. Every provider hook can capture the workspace: the members that a
// restore starts are often still at it when the restore ends, and so is one
// whose turn just ended when a person saves or removes a named snapshot.
const publicationWait = 5 * time.Second

func acceptRestored(root home.Root, key, selected string, expectedProtected *string) (bool, error) {
	store, err := awaitPublicationKey(root, key)
	if err != nil {
		return false, err
	}
	defer store.close()
	return store.acceptRestoredGeneration(selected, expectedProtected)
}

// awaitPublicationKey opens the store for a command, which waits publicationWait.
func awaitPublicationKey(root home.Root, key string) (*publicationStore, error) {
	ctx, cancel := context.WithTimeout(context.Background(), publicationWait)
	defer cancel()
	return waitPublicationKey(ctx, root, key)
}

// waitPublicationKey opens the store as soon as its lock is free, and reports
// ErrSnapshotBusy when ctx ends first.
func waitPublicationKey(ctx context.Context, root home.Root, key string) (*publicationStore, error) {
	retry := time.NewTicker(25 * time.Millisecond)
	defer retry.Stop()
	for {
		store, err := openPublicationKey(root, key)
		if !errors.Is(err, ErrSnapshotBusy) {
			return store, err
		}
		select {
		case <-retry.C:
		case <-ctx.Done():
			return nil, err
		}
	}
}

func (store *publicationStore) acceptRestoredGeneration(selected string, expectedProtected *string) (bool, error) {
	catalogue, err := readCatalogue(store.directory)
	if err != nil || catalogue == nil {
		return false, err
	}
	if catalogue.Protected == nil || expectedProtected == nil {
		if catalogue.Protected != expectedProtected {
			return false, nil
		}
	} else if *catalogue.Protected != *expectedProtected {
		return false, nil
	}
	if _, found := catalogue.Find(selected); !found {
		return false, nil
	}
	if catalogue.Protected != nil && *catalogue.Protected == selected {
		return true, nil
	}
	catalogue.Protected = &selected
	err = store.commitCatalogue(catalogue)
	return err == nil, err
}

func (s *publicationStore) commitCatalogue(catalogue *Catalogue) error {
	index, err := json.Marshal(struct {
		Version   uint64       `json:"version"`
		Protected *string      `json:"protected"`
		Entries   []Generation `json:"entries"`
	}{Version: 1, Protected: catalogue.Protected, Entries: catalogue.Entries})
	if err != nil {
		return err
	}
	if s.damagedIndex || catalogue.Rebuilt {
		if err := s.setAside(indexFile); err != nil {
			return err
		}
		s.damagedIndex, catalogue.Rebuilt = false, false
	}
	return s.publishFile(indexFile, index, publishReplace)
}

func (s *publicationStore) publishLatest(body []byte) error {
	if s.damagedLatest {
		if err := s.setAside(latestFile); err != nil {
			return err
		}
		s.damagedLatest = false
	}
	return s.publishFile(latestFile, body, publishReplace)
}

// previous is the newest saved workspace that can be read: the latest committed
// generation wins over the legacy projection after a crash. It reads only
// latest.json, the index and the latest generation, and remembers what is
// damaged; checkRetained has the rest, for a publication.
func (s *publicationStore) previous(socket string) (*Document, *Catalogue, error) {
	return previousDocument(s, func(name string) (Document, error) { return acquireSnapshot(s.directory, socket, name) },
		func(catalogue *Catalogue, entry Generation) (Document, error) {
			return acquireGeneration(s.directory, socket, catalogue, entry)
		})
}

func previousDocument[D any](s *publicationStore, legacy func(name string) (D, error),
	generation func(*Catalogue, Generation) (D, error),
) (previous *D, catalogue *Catalogue, _ error) {
	latest, err := legacy(latestFile)
	if err == nil {
		previous = &latest
	}
	if s.damagedLatest = err != nil && !errors.Is(err, fs.ErrNotExist); s.damagedLatest {
		if data, err := readPrivateDocument(s.directory, latestFile, errSnapshot); err == nil && otherVersion(data) {
			return nil, nil, ErrOtherVersion
		}
	}
	catalogue, err = readCatalogue(s.directory)
	if errors.Is(err, errCatalogue) {
		// Also an index that a reader refuses is replaced by one that knows
		// every readable file: prune deletes those that the index lacks.
		catalogue, err = rebuildCatalogue(s.directory)
	}
	s.damagedIndex = errors.Is(err, errCatalogue) || catalogue != nil && catalogue.Rebuilt
	if err != nil && !s.damagedIndex {
		return nil, nil, err
	}
	if catalogue == nil {
		return previous, nil, nil
	}
	found, damaged := newestReadable(catalogue, func(entry Generation) (D, error) { return generation(catalogue, entry) })
	if s.damagedNewest = damaged; found != nil {
		previous = found
	}
	return previous, catalogue, nil
}

// damaged says that a save is due although nothing changed.
func (s *publicationStore) damaged() bool {
	return s.damagedLatest || s.damagedIndex || s.damagedNewest
}

func (s *publicationStore) retain(body []byte, capturedAtMs uint64, panes, agents int) (Generation, error) {
	entry := Generation{ID: "g:" + digestHex(body), CapturedAtMs: capturedAtMs,
		Panes: uint16(panes), Agents: uint16(agents)}
	name := "auto-" + entry.ID[2:] + ".json"
	err := s.publishFile(name, body, publishImmutable)
	if errors.Is(err, ErrSnapshotExists) {
		existing, readErr := readPrivateDocument(s.directory, name, errCatalogue)
		if readErr != nil {
			return Generation{}, readErr
		}
		if err = nil; !bytes.Equal(existing, body) {
			if err = s.setAside(name); err == nil {
				err = s.publishFile(name, body, publishImmutable)
			}
		}
	}
	return entry, err
}

func (s *publicationStore) commitGeneration(catalogue *Catalogue, body []byte, readDigest func(string) (string, error)) (bool, error) {
	if err := s.commitCatalogue(catalogue); err != nil {
		return false, err
	}
	if err := s.publishLatest(body); err != nil {
		return false, err
	}
	if err := s.prune(catalogue, readDigest); err != nil {
		return false, err
	}
	return true, nil
}

// appendJudged adds a generation. A shrink lacks a member that is owed; the
// generation before it stays protected.
func (c *Catalogue) appendJudged(entry Generation, shrink bool) {
	if _, exists := c.Find(entry.ID); exists {
		return
	}
	entry.Shrink = shrink
	if !entry.Shrink || c.Protected == nil {
		c.Protected = &entry.ID
	}
	c.Entries = append(c.Entries, entry)
	c.retain()
}

// retain drops what no retention rule keeps, in publication order. A layout
// that degrades within one hour cannot push out the fullest one before it.
func (c *Catalogue) retain() {
	kept := make(map[string]bool)
	if c.Protected != nil {
		kept[*c.Protected] = true
	}
	// A damaged one takes no place from a good one.
	entries := slices.DeleteFunc(slices.Clone(c.Entries), func(entry Generation) bool { return entry.unreadable })
	damaged := 0
	for _, entry := range slices.Backward(c.Entries) {
		if entry.unreadable && damaged < damagedGenerations &&
			entry.CapturedAtMs+dailyGenerations*24*hourMs > c.Entries[len(c.Entries)-1].CapturedAtMs {
			kept[entry.ID] = true
			damaged++
		}
	}
	for _, entry := range entries[max(len(entries)-recentGenerations, 0):] {
		kept[entry.ID] = true
	}
	for _, rule := range []struct {
		span  uint64
		count int
	}{{hourMs, hourlyGenerations}, {24 * hourMs, dailyGenerations}} {
		fullest := make(map[uint64]Generation)
		for _, entry := range slices.Backward(entries) {
			best, seen := fullest[entry.CapturedAtMs/rule.span]
			if !seen && len(fullest) == rule.count {
				continue
			}
			if !seen || entry.Agents > best.Agents || entry.Agents == best.Agents && entry.Panes > best.Panes {
				fullest[entry.CapturedAtMs/rule.span] = entry
			}
		}
		for _, entry := range fullest {
			kept[entry.ID] = true
		}
	}
	c.Entries = slices.DeleteFunc(c.Entries, func(entry Generation) bool { return !kept[entry.ID] })
}

// Prune only private, valid, unreferenced content addressed snapshots. Never
// delete a named file or a similarly named file with different bytes.
func (s *publicationStore) prune(catalogue *Catalogue, readDigest func(string) (string, error)) error {
	entries, err := s.directory.ReadDir(257)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if len(entries) > 256 {
		return errCatalogue
	}
	for _, entry := range entries {
		name := entry.Name()
		digest, found := strings.CutPrefix(name, "auto-")
		digest, suffix := strings.CutSuffix(digest, ".json")
		id := "g:" + digest
		if !found || !suffix || !validGenerationID(id) {
			continue
		}
		if _, retained := catalogue.Find(id); retained {
			continue
		}
		actual, err := readDigest(name)
		if err != nil || actual != digest {
			continue
		}
		if err := s.root.Remove(name); err != nil {
			return err
		}
	}
	return s.directory.Sync()
}

type publicationStore struct {
	directory *os.File
	root      *os.Root
	lock      *os.File
	// What previous could not read. The next save writes it again.
	damagedLatest, damagedIndex, damagedNewest bool
}

func ensureWorkspaceStore(root home.Root, key string) error {
	base, err := os.OpenRoot(root.Dir)
	if err != nil {
		return err
	}
	defer base.Close()
	if err := base.Mkdir("workspace", 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	parent, err := base.Open(".")
	if err != nil {
		return err
	}
	defer parent.Close()
	pinned, err := openPrivateDirectory(parent, "workspace")
	if err != nil {
		return err
	}
	defer pinned.Close()
	workspace, err := base.OpenRoot("workspace")
	if err != nil {
		return err
	}
	defer workspace.Close()
	original, err := pinned.Stat()
	if err != nil {
		return err
	}
	current, err := workspace.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(original, current) {
		return errPrivateDirectory
	}
	if err := workspace.Mkdir(key, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return nil
}

func openPublicationStore(homeRoot home.Root, socket string) (*publicationStore, error) {
	if socket == "" {
		return nil, errCatalogue
	}
	return openPublicationKey(homeRoot, digestHex([]byte(socket)))
}

func openPublicationKey(homeRoot home.Root, key string) (_ *publicationStore, err error) {
	store := &publicationStore{}
	defer func() {
		if err != nil {
			store.close()
		}
	}()
	store.directory, err = openStoreKey(homeRoot, key)
	if err != nil {
		return nil, err
	}
	// Bind the mutation root to the same private directory verified by
	// openSocketStore, even if the pathname was replaced in between.
	store.root, err = os.OpenRoot(filepath.Join(homeRoot.Dir, "workspace", key))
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

func (s *publicationStore) close() {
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

type publicationMode uint8

const (
	publishImmutable publicationMode = iota
	publishReplace
	publishEphemeral
)

func (s *publicationStore) publishFile(destination string, data []byte, mode publicationMode) error {
	staging := "." + destination + "." + rand.Text() + ".tmp"
	file, err := sys.OpenEntryNoFollow(s.directory, staging, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer s.root.Remove(staging)
	_, err = file.Write(data)
	if err == nil && mode != publishEphemeral {
		err = file.Sync()
	}
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	if mode != publishImmutable {
		if err := s.root.Rename(staging, destination); err != nil || mode == publishEphemeral {
			return err
		}
		return s.directory.Sync()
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
