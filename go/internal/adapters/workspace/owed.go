package workspace

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// owedFile lists the members that a store owes: everybody it saved who was not
// taken out on purpose. It has no .json name, so no listing takes it for a
// snapshot, and an older release does not read it.
const owedFile = "owed-members"

var errOwed = errors.New("Invalid list of owed members.")

// savedCapture is one saved workspace of either kind of host.
type savedCapture[S any] interface {
	// owedIdentities are the members that a restore can start.
	owedIdentities() []SnapshotIdentity
	// only cuts out these members and the windows they are in.
	only(keep func(id string) bool) (S, bool)
	// endedBy marks every member as ended, if the later capture could have seen
	// them: a new tmux server only does not have them yet.
	endedBy(later S) S
	byThisRelease() bool
	savedAt() uint64
}

// owedPiece is a cut of one capture with the members nobody saw later. It
// holds their windows itself, so pruning a generation loses nobody.
type owedPiece[S savedCapture[S]] struct {
	saved S
	// doubted members are named and not started: an older release, which does
	// not know the list, may have taken them out.
	doubted bool
}

// owedList has each member in exactly one piece, the newest that has it.
type owedList[S savedCapture[S]] struct {
	// generation is the last one the list has taken in, and at is its time.
	generation string
	at         uint64
	pieces     []owedPiece[S] // newest first
}

// owedCodec reads and writes the captures of one kind of host.
type owedCodec[S savedCapture[S]] struct {
	encode     func(S) ([]byte, error)
	decode     func([]byte) (S, error)
	generation func(store *os.File, catalogue *Catalogue, entry Generation) (S, error)
}

func tmuxOwed(socket string) owedCodec[Snapshot] {
	return owedCodec[Snapshot]{EncodeSnapshot, DecodeSnapshot, func(store *os.File, catalogue *Catalogue, entry Generation) (Snapshot, error) {
		document, err := acquireGeneration(store, socket, catalogue, entry)
		return document.Snapshot, err
	}}
}

var builtinOwed = owedCodec[BuiltinSnapshot]{EncodeBuiltin, DecodeBuiltin, func(store *os.File, catalogue *Catalogue, entry Generation) (BuiltinSnapshot, error) {
	document, err := readBuiltinSelection(store, "auto-"+entry.ID[2:]+".json", catalogue, &entry)
	return document.snapshot, err
}}

func (s Snapshot) byThisRelease() bool { return s.Listed }
func (s Snapshot) savedAt() uint64     { return s.CapturedAtMs }

func (s Snapshot) owedIdentities() []SnapshotIdentity {
	var members []SnapshotIdentity
	for _, pane := range s.Panes {
		if pane.Identity != nil && pane.Command == nil {
			members = append(members, *pane.Identity)
		}
	}
	return members
}

func (s Snapshot) only(keep func(id string) bool) (Snapshot, bool) {
	windows := make(map[string]bool)
	for _, pane := range s.Panes {
		if pane.Identity != nil && pane.Command == nil && keep(pane.Identity.ID) {
			windows[pane.Window] = true
		}
	}
	return s.cut(windows, keep)
}

// cut keeps these windows, and in them only the chosen members.
func (s Snapshot) cut(windows map[string]bool, keep func(id string) bool) (Snapshot, bool) {
	s = s.inWindows(windows)
	for i := range s.Panes {
		pane := &s.Panes[i]
		if pane.Identity != nil && (pane.Command != nil || !keep(pane.Identity.ID)) {
			pane.Identity = nil
		}
		pane.Command = nil
	}
	return s, len(s.Panes) != 0
}

// inWindows keeps these windows as they are.
func (s Snapshot) inWindows(windows map[string]bool) Snapshot {
	var sessions []SnapshotSession
	for _, session := range s.Sessions {
		session.Windows = slices.DeleteFunc(slices.Clone(session.Windows), func(link SnapshotLink) bool { return !windows[link.Window] })
		if len(session.Windows) == 0 {
			continue
		}
		if !slices.ContainsFunc(session.Windows, func(link SnapshotLink) bool { return link.Active }) {
			session.Windows[0].Active = true
		}
		sessions = append(sessions, session)
	}
	s.Windows = slices.DeleteFunc(slices.Clone(s.Windows), func(window SnapshotWindow) bool { return !windows[window.ID] })
	s.Panes = slices.DeleteFunc(slices.Clone(s.Panes), func(pane SnapshotPane) bool { return !windows[pane.Window] })
	s.Sessions = sessions
	return s
}

func (s Snapshot) endedBy(later Snapshot) Snapshot {
	if !sameSnapshotServer(s.Server, later.Server) {
		return s
	}
	s.Panes = slices.Clone(s.Panes)
	for i := range s.Panes {
		if s.Panes[i].Identity != nil {
			identity := *s.Panes[i].Identity
			identity.Ended, s.Panes[i].Identity = true, &identity
		}
	}
	return s
}

func (s BuiltinSnapshot) endedBy(BuiltinSnapshot) BuiltinSnapshot {
	s.Members = slices.Clone(s.Members)
	for i := range s.Members {
		s.Members[i].Identity.Ended = true
	}
	return s
}

func (s BuiltinSnapshot) byThisRelease() bool { return s.Listed }
func (s BuiltinSnapshot) savedAt() uint64     { return s.CapturedAtMs }

func (s BuiltinSnapshot) owedIdentities() []SnapshotIdentity {
	members := make([]SnapshotIdentity, 0, len(s.Members))
	for _, member := range s.Members {
		members = append(members, member.Identity)
	}
	return members
}

func (s BuiltinSnapshot) only(keep func(id string) bool) (BuiltinSnapshot, bool) {
	s.Members = slices.DeleteFunc(slices.Clone(s.Members), func(member BuiltinMember) bool { return !keep(member.Identity.ID) })
	return s, len(s.Members) != 0
}

// owes tells whether a member is on the list. A doubted one is not started.
func (l owedList[S]) owes(id string, doubted bool) bool {
	return slices.ContainsFunc(l.pieces, func(piece owedPiece[S]) bool {
		return piece.doubted == doubted && slices.ContainsFunc(piece.saved.owedIdentities(), func(member SnapshotIdentity) bool { return member.ID == id })
	})
}

// drop takes members off the list and reports whether anybody was on it.
func (l *owedList[S]) drop(gone func(id string) bool) (changed bool) {
	pieces := l.pieces[:0:0]
	for _, piece := range l.pieces {
		if !slices.ContainsFunc(piece.saved.owedIdentities(), func(member SnapshotIdentity) bool { return gone(member.ID) }) {
			pieces = append(pieces, piece)
			continue
		}
		changed = true
		if rest, some := piece.saved.only(func(id string) bool { return !gone(id) }); some {
			piece.saved = rest
			pieces = append(pieces, piece)
		}
	}
	l.pieces = pieces
	return changed
}

// take puts the members of a newer capture on the list. One whose agent had
// ended stays there and is not put there: somebody may have stopped it. Whom
// the capture lacks has ended.
func (l *owedList[S]) take(saved S, generation string) {
	present := make(map[string]bool)
	for _, member := range saved.owedIdentities() {
		if !member.Ended || l.owes(member.ID, false) || l.owes(member.ID, true) {
			present[member.ID] = true
		}
	}
	l.drop(func(id string) bool { return present[id] })
	for i := range l.pieces {
		l.pieces[i].saved = l.pieces[i].saved.endedBy(saved)
	}
	if cut, some := saved.only(func(id string) bool { return present[id] }); some {
		l.pieces = slices.Insert(l.pieces, 0, owedPiece[S]{saved: cut})
	}
	l.generation, l.at = generation, saved.savedAt()
}

// add puts chosen members of an older generation on the list, unless they are
// there already.
func (l *owedList[S]) add(saved S, chosen func(SnapshotIdentity) bool) bool {
	wanted := make(map[string]bool)
	for _, member := range saved.owedIdentities() {
		if chosen(member) && !l.owes(member.ID, false) {
			wanted[member.ID] = true
		}
	}
	cut, some := saved.only(func(id string) bool { return wanted[id] })
	if some {
		l.drop(func(id string) bool { return wanted[id] })
		l.pieces = append(l.pieces, owedPiece[S]{saved: cut})
	}
	return some
}

// misses reports whether the capture lacks a member that is owed.
func (l owedList[S]) misses(saved S) bool {
	present := make(map[string]bool)
	for _, member := range saved.owedIdentities() {
		present[member.ID] = true
	}
	return slices.ContainsFunc(l.pieces, func(piece owedPiece[S]) bool {
		return !piece.doubted && slices.ContainsFunc(piece.saved.owedIdentities(), func(member SnapshotIdentity) bool { return !present[member.ID] })
	})
}

// savedInPane is the member of a saved pane, named as a restore marks panes.
func savedInPane(list owedList[Snapshot], marks ...string) *SnapshotIdentity {
	for _, piece := range list.pieces {
		for _, pane := range piece.saved.Panes {
			if !piece.doubted && pane.Identity != nil && slices.Contains(marks, restoredFrom(piece.saved.Server, pane.ID)) {
				member := *pane.Identity
				return &member
			}
		}
	}
	return nil
}

type owedWire struct {
	Version    uint64 `json:"version"`
	Generation string `json:"generation"`
	// CapturedAtMs is the time of that generation. The first lists lack it.
	CapturedAtMs uint64          `json:"capturedAtMs"`
	Pieces       []owedPieceWire `json:"pieces"`
}

type owedPieceWire struct {
	Doubted bool           `json:"doubted"`
	Saved   jsontext.Value `json:"saved"`
}

func readOwed[S savedCapture[S]](store *os.File, codec owedCodec[S]) (list owedList[S], _ error) {
	data, err := readPrivateDocument(store, owedFile, errOwed)
	if err != nil {
		return list, err
	}
	var wire owedWire
	if json.Unmarshal(data, &wire) != nil || wire.Version != 1 || !validGenerationID(wire.Generation) {
		return list, errOwed
	}
	list.generation, list.at = wire.Generation, wire.CapturedAtMs
	for _, piece := range wire.Pieces {
		saved, err := codec.decode(piece.Saved)
		if err != nil {
			return owedList[S]{}, errOwed
		}
		list.pieces = append(list.pieces, owedPiece[S]{saved, piece.Doubted})
		list.at = max(list.at, saved.savedAt())
	}
	return list, nil
}

func (s *publicationStore) writeOwed(encode func() (owedWire, error)) error {
	wire, err := encode()
	if err != nil {
		return err
	}
	data, err := json.Marshal(wire, json.FormatNilSliceAsNull(false))
	if err != nil {
		return err
	}
	if len(data) > maxDocumentBytes {
		return errOwed
	}
	return s.publishFile(owedFile, data, publishReplace)
}

func (l owedList[S]) wire(codec owedCodec[S]) func() (owedWire, error) {
	return func() (owedWire, error) {
		wire := owedWire{Version: 1, Generation: l.generation, CapturedAtMs: l.at}
		for _, piece := range l.pieces {
			saved, err := codec.encode(piece.saved)
			if err != nil {
				return owedWire{}, err
			}
			wire.Pieces = append(wire.Pieces, owedPieceWire{piece.doubted, saved})
		}
		return wire, nil
	}
}

// loadOwed reads the list and takes in every generation it has not seen. Stale
// says that the file does not say all of this yet. A list that is missing or
// damaged is made again from the generations, and problem says what was wrong
// with a damaged one; it is never a reason to refuse a save or a restore.
//
// A generation that this release wrote and the list has not seen is a save that
// ended before its list was written. One of an older release is different: that
// release may have taken members out without the list, so whoever is not in it
// is named and no longer started.
//
// The generation that the list names can be gone. Then only later ones are new:
// an older one would put back whoever was taken out since.
func loadOwed[S savedCapture[S]](store *os.File, catalogue *Catalogue, codec owedCodec[S]) (list owedList[S], stale bool, problem error) {
	list, err := readOwed(store, codec)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		problem = err
	}
	if catalogue == nil {
		return list, err != nil, problem
	}
	from := slices.IndexFunc(catalogue.Entries, func(entry Generation) bool { return entry.ID == list.generation }) + 1
	gone := err == nil && from == 0
	doubtUntil := -1
	if err != nil {
		doubtUntil = len(catalogue.Entries) - 1
		if catalogue.Protected != nil {
			doubtUntil = slices.IndexFunc(catalogue.Entries, func(entry Generation) bool { return entry.ID == *catalogue.Protected })
		}
	}
	doubt := func() {
		for i := range list.pieces {
			list.pieces[i].doubted = true
		}
	}
	older := false
	for index, entry := range catalogue.Entries[from:] {
		if gone && entry.CapturedAtMs <= list.at {
			continue
		}
		stale = true
		saved, readErr := codec.generation(store, catalogue, entry)
		if readErr != nil {
			continue
		}
		if err == nil && !older && !saved.byThisRelease() {
			older = true
			doubt()
		}
		if index == doubtUntil {
			// Before the protected generation nobody recorded who was taken out.
			doubt()
		}
		if err != nil {
			// Without a list, nobody can tell an agent that was stopped from one
			// that ended by itself. One start too many is cheaper than a loss.
			for _, member := range saved.owedIdentities() {
				if member.Ended && !list.owes(member.ID, false) {
					list.pieces = append(list.pieces, cutOne(saved, member.ID))
				}
			}
		}
		list.take(saved, entry.ID)
	}
	return list, stale || err != nil, problem
}

func cutOne[S savedCapture[S]](saved S, id string) owedPiece[S] {
	cut, _ := saved.only(func(other string) bool { return other == id })
	return owedPiece[S]{saved: cut}
}

// TakenOutError says that a member was taken out, but not off a store's list.
type TakenOutError struct{ Files []string }

func (e *TakenOutError) Error() string {
	return "A list of saved members could not be written, so a restore may start the member again."
}

// ForgetMember takes a member off the list of every host, because a person
// took it out: a restore no longer starts it. It waits for a capture that is
// under way, which may have seen the member still there.
func ForgetMember(ctx context.Context, root home.Root, id core.IdentityID, nowMs uint64) error {
	directory, err := openWorkspaceDirectory(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer directory.Close()
	entries, err := directory.ReadDir(captureRecordLimit)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, publicationWait)
	defer cancel()
	var failed []string
	for _, entry := range entries {
		key := entry.Name()
		if !validStoreKey(key) {
			continue
		}
		if err := forgetInStore(ctx, root, key, id, nowMs, nil); err != nil {
			failed = append(failed, filepath.Join(root.Dir, "workspace", key, owedFile))
		}
	}
	if len(failed) != 0 {
		return &TakenOutError{failed}
	}
	return nil
}

// forgetInStore takes a member off one list. With movedAt it does so only if
// the list saw the member before that time: a later save has them back here.
func forgetInStore(ctx context.Context, root home.Root, key string, id core.IdentityID, nowMs uint64, movedAt *uint64) error {
	store, err := waitPublicationKey(ctx, root, key)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer store.close()
	catalogue, err := readCatalogue(store.directory)
	if err != nil {
		return err
	}
	if key != builtinStoreKey {
		_, err := forgetOwed(store, catalogue, tmuxOwed(""), id, movedAt)
		return err
	}
	if back, err := forgetOwed(store, catalogue, builtinOwed, id, movedAt); err != nil || back {
		return err
	}
	// An older release starts everybody in the protected generation.
	_, err = store.forgetBuiltinMember(id, nowMs)
	return err
}

// movedWithin bounds the visit to the other stores after a save.
const movedWithin = 500 * time.Millisecond

// finishMoves takes the members that run in this store off the lists of all
// others. It comes after this store's own list was written, so a member that
// moved is on one list or on both, and never on none. What is left on both is
// started once, where it was seen last.
func finishMoves(ctx context.Context, root home.Root, key string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), movedWithin)
	defer cancel()
	here := owedSince(root, key)
	directory, err := openWorkspaceDirectory(root)
	if err != nil {
		return
	}
	defer directory.Close()
	entries, _ := directory.ReadDir(captureRecordLimit)
	for _, entry := range entries {
		other := entry.Name()
		if other == key || !validStoreKey(other) {
			continue
		}
		for _, id := range owedSince(root, other).all {
			if at, running := here.running[id]; running {
				_ = forgetInStore(ctx, root, other, core.IdentityID(id), uint64(time.Now().UnixMilli()), &at)
			}
		}
	}
}

// owedSeen is whom a list has, and when its newest save saw a member running.
type owedSeen struct {
	all     []string
	running map[string]uint64
}

func owedSince(root home.Root, key string) owedSeen {
	store, err := openStoreKey(root, key)
	if err != nil {
		return owedSeen{}
	}
	defer store.Close()
	if key == builtinStoreKey {
		list, _ := readOwed(store, builtinOwed)
		return list.lastSeen()
	}
	list, _ := readOwed(store, tmuxOwed(""))
	return list.lastSeen()
}

func (l owedList[S]) lastSeen() owedSeen {
	seen := owedSeen{running: make(map[string]uint64)}
	for index, piece := range l.pieces {
		for _, member := range piece.saved.owedIdentities() {
			seen.all = append(seen.all, member.ID)
			if index == 0 && !piece.doubted && !member.Ended {
				seen.running[member.ID] = piece.saved.savedAt()
			}
		}
	}
	return seen
}

// forgetOwed reports back when the member stays, because this list saw them
// after they had moved.
func forgetOwed[S savedCapture[S]](store *publicationStore, catalogue *Catalogue, codec owedCodec[S], id core.IdentityID, movedAt *uint64) (back bool, _ error) {
	list, _, _ := loadOwed(store.directory, catalogue, codec)
	gone := func(member string) bool { return member == string(id) }
	if movedAt != nil && slices.ContainsFunc(list.pieces, func(piece owedPiece[S]) bool {
		_, some := piece.saved.only(gone)
		return some && piece.saved.savedAt() > *movedAt
	}) {
		return true, nil
	}
	if list.generation == "" || !list.drop(gone) {
		return false, nil
	}
	return false, store.writeOwed(list.wire(codec))
}
