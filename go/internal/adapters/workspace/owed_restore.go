package workspace

import (
	"path/filepath"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

// StoreNote is what a plain restore of one store knows beside its workspaces.
type StoreNote struct {
	// Seen is when each member it starts was last saved.
	Seen map[string]uint64
	// Doubted members are named and not started: only workspaces hold them that
	// were saved before an older release, or before the list, could tell whether
	// somebody took them out.
	Doubted []SourceMember
	// Damaged is a list of owed members that could not be read. It was made
	// again from the saved workspaces.
	Damaged string
	// NotOpened counts the windows without a member of the newest workspace
	// that this restore leaves out.
	NotOpened *WindowsNotOpened
}

// WindowsNotOpened are windows of a workspace which a restore did not open
// first. Each has a plain pane beside a member, who opens elsewhere: to open it
// again would leave an empty pane in the member's place.
type WindowsNotOpened struct {
	Host         string `json:"host"`
	Socket       string `json:"socket"`
	Generation   string `json:"generation"`
	CapturedAtMs uint64 `json:"capturedAtMs"`
	Windows      int    `json:"windows"`
}

// PlainWindows are the windows without a member that only the newest workspace
// of a tmux server holds. A restore opens them last. It reads them before it
// opens anything, as the first save afterwards can prune that workspace. An
// older release did not record which pane stands for which, so its workspace says
// nothing certain and opens none: one shell too few is better than two.
func PlainWindows(root home.Root, first Source, rest []Source) (*Source, *WindowsNotOpened) {
	if first.Host != "tmux" || first.Document.Generation == nil {
		return nil, nil
	}
	store, err := openSocketStore(root, first.Socket)
	if err != nil {
		return nil, nil
	}
	defer store.Close()
	catalogue, err := readCatalogue(store)
	if err != nil || catalogue == nil {
		return nil, nil
	}
	entry, found := catalogue.newestWithAgents()
	if !found || entry.ID == first.Document.Generation.ID {
		return nil, nil
	}
	newest, err := acquireGeneration(store, first.Socket, catalogue, entry)
	if err != nil || !newest.Snapshot.Listed {
		return nil, nil
	}
	opened := []Snapshot{first.Document.Snapshot}
	for _, source := range rest {
		opened = append(opened, source.Document.Snapshot)
	}
	plain, mixed := plainWindows(newest.Snapshot, opened)
	var last *Source
	if len(plain.Windows) != 0 {
		if body, err := EncodeSnapshot(plain); err == nil {
			last = &Source{Host: first.Host, Socket: first.Socket,
				Document: Document{Snapshot: plain, Bytes: body, Digest: digestHex(body), Rest: true, PlainOf: entry.ID}}
		}
	}
	if last == nil {
		mixed += len(plain.Windows)
	}
	if mixed == 0 {
		return last, nil
	}
	return last, &WindowsNotOpened{first.Host, first.Socket, entry.ID, entry.CapturedAtMs, mixed}
}

// leaveOutTakenMembers turns the pane of a member that a person took out after
// this save into a plain one, and marks who had ended before the last save.
func (d *Document) leaveOutTakenMembers(root home.Root, socket string) {
	owed, _ := owedOf(root, digestHex([]byte(socket)), tmuxOwed(socket))
	if owed.generation == "" {
		return
	}
	panes := slices.Clone(d.Snapshot.Panes)
	for i := range panes {
		identity := panes[i].Identity
		if identity == nil || panes[i].Command != nil {
			continue
		}
		if ended, owes := owed.ended(identity.ID); owes {
			member := *identity
			member.Ended, panes[i].Identity = ended, &member
		} else if identity.Unverified == nil || *identity.Unverified != paneUnnamed {
			panes[i].Identity = nil
		}
	}
	d.Snapshot.Panes = panes
}

func owedOf[S savedCapture[S]](root home.Root, key string, codec owedCodec[S]) (list owedList[S], damaged string) {
	store, err := openStoreKey(root, key)
	if err != nil {
		return list, ""
	}
	defer store.Close()
	catalogue, err := readCatalogue(store)
	if err != nil || catalogue == nil {
		return list, "" // A legacy store has no list yet.
	}
	list, _, problem := loadOwed(store, catalogue, codec)
	if problem != nil {
		damaged = filepath.Join(root.Dir, "workspace", key, owedFile)
	}
	return list, damaged
}

// SavedStore reads who a store owes. Host is tmux or pty.
func SavedStore(root home.Root, host, socket string) StoreNote {
	if host == builtinStoreKey {
		list, damaged := owedOf(root, builtinStoreKey, builtinOwed)
		return list.note(func(s BuiltinSnapshot) uint64 { return s.CapturedAtMs }, damaged)
	}
	if host != "tmux" {
		return StoreNote{}
	}
	list, damaged := owedOf(root, digestHex([]byte(socket)), tmuxOwed(socket))
	return list.note(func(s Snapshot) uint64 { return s.CapturedAtMs }, damaged)
}

// ended says whether a member that is started had ended before the last save.
func (l owedList[S]) ended(id string) (ended, owes bool) {
	for _, piece := range l.pieces {
		for _, member := range piece.saved.owedIdentities() {
			if member.ID == id && !piece.doubted {
				return member.Ended, true
			}
		}
	}
	return false, false
}

func (l owedList[S]) note(at func(S) uint64, damaged string) StoreNote {
	note := StoreNote{Seen: make(map[string]uint64), Damaged: damaged}
	for _, piece := range l.pieces {
		for _, member := range piece.saved.owedIdentities() {
			if piece.doubted {
				note.Doubted = append(note.Doubted, SourceMember{ID: member.ID, Name: member.Name})
			} else {
				note.Seen[member.ID] = at(piece.saved)
			}
		}
	}
	return note
}

// Rest is what a plain restore opens after its first workspace: the windows of
// everybody who is owed and whom that one lacks, newest first.
func Rest(root home.Root, first Source) []Source {
	held := make(map[string]bool)
	for _, member := range first.Members() {
		held[member.ID] = true
	}
	lacking := func(id string) bool { return !held[id] }
	var rest []Source
	if first.Host == builtinStoreKey {
		list, _ := owedOf(root, builtinStoreKey, builtinOwed)
		for _, piece := range list.pieces {
			saved, some := piece.saved.only(lacking)
			if !some || piece.doubted {
				continue
			}
			body, err := EncodeBuiltin(saved)
			if err != nil {
				continue
			}
			source := builtinSource(BuiltinRestoreChoice{document: BuiltinDocument{snapshot: saved, bytes: body, entry: SnapshotEntry{
				Digest: digestHex(body), CapturedAtMs: saved.CapturedAtMs, Panes: len(saved.Members), Agents: saved.agents()}}})
			source.Document.Rest = true
			rest = append(rest, source)
		}
		return rest
	}
	list, _ := owedOf(root, digestHex([]byte(first.Socket)), tmuxOwed(first.Socket))
	for _, piece := range list.pieces {
		saved, some := piece.saved.only(lacking)
		if !some || piece.doubted {
			continue
		}
		body, err := EncodeSnapshot(saved)
		if err != nil {
			continue
		}
		rest = append(rest, Source{Host: first.Host, Socket: first.Socket,
			Document: Document{Snapshot: saved, Bytes: body, Digest: digestHex(body), Rest: true}})
	}
	return rest
}

// plainWindows cuts out the windows of the newest save that nothing in opened
// brings back: those with a pane of no member, which no pane there stands for.
// mixed counts the ones that have a member too.
func plainWindows(newest Snapshot, opened []Snapshot) (_ Snapshot, mixed int) {
	there := make(map[string]bool)
	for _, snapshot := range opened {
		for _, pane := range snapshot.Panes {
			there[restoredFrom(snapshot.Server, pane.ID)] = true
			if pane.StandsFor != "" {
				there[pane.StandsFor] = true
			}
		}
	}
	windows := make(map[string]bool)
	for _, pane := range newest.Panes {
		if pane.Identity == nil && pane.Command == nil {
			windows[pane.Window] = true
		}
	}
	for _, pane := range newest.Panes {
		if there[restoredFrom(newest.Server, pane.ID)] || there[pane.StandsFor] {
			delete(windows, pane.Window)
		}
	}
	for _, pane := range newest.Panes {
		if windows[pane.Window] && (pane.Identity != nil || pane.Command != nil) {
			delete(windows, pane.Window)
			mixed++
		}
	}
	plain, _ := newest.cut(windows, func(string) bool { return false })
	return plain, mixed
}

// notOpenYet leaves out the windows that are open already: this very one, on a
// server that still runs, or one that an earlier restore opened for it.
func (s Snapshot) notOpenYet(sameServer bool, marked func(mark string) bool) Snapshot {
	windows := make(map[string]bool)
	for _, pane := range s.Panes {
		windows[pane.Window] = !sameServer
	}
	for _, pane := range s.Panes {
		if marked(restoredFrom(s.Server, pane.ID)) || pane.StandsFor != "" && marked(pane.StandsFor) {
			windows[pane.Window] = false
		}
	}
	left, _ := s.cut(windows, func(string) bool { return false })
	return left
}
