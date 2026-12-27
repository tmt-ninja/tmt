package objectchannel

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/tmt-ninja/tmt/go/internal/extstate"
	model "github.com/tmt-ninja/tmt/go/internal/pagemodel"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const stagePrefix = ".stage-"

var ErrFull = errors.New("COLAB_ATTACHMENT_SLOTS_FULL")

// Slots belongs to one Colab serve lease. The record is the native v1
// attach-slots/<id>/slot.json. Claims never span two different slots.
type Slots struct {
	dir      string
	allocate sync.Mutex
	mu       sync.Mutex
	busy     map[string]chan struct{}
	watches  map[*watch]bool
}

type watch struct {
	page    string
	arrived bool
}

type record struct {
	Version  int            `json:"version"`
	Page     string         `json:"page"`
	Filename string         `json:"filename"`
	Legacy   jsontext.Value `json:"mediaType,omitempty"`
	Created  uint64         `json:"createdMs"`
	Sealed   *frozen        `json:"sealed,omitempty"`
	Done     *uint64        `json:"doneMs,omitzero"`
	Replaces string         `json:"replaces,omitempty"`
	Repaired bool           `json:"referencesRepaired,omitzero"`
}
type frozen struct {
	Transfer   string                     `json:"transferId"`
	Base       string                     `json:"base"`
	Descriptor model.AttachmentDescriptor `json:"descriptor"`
}
type slot struct {
	dir string
	record
}

func private(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !privateDir(info) {
		return ErrDenied
	}
	return nil
}

func privateDir(info os.FileInfo) bool {
	return info.IsDir() && info.Mode().Perm() == 0700 && sys.FileOwnedByEffectiveUser(info)
}

func syncDir(path string) error {
	dir, err := sys.OpenReadOnlyNoFollow(path)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

// OpenSlots creates nothing. Stage makes the folder for the first file.
func OpenSlots(layout *extstate.Layout) (*Slots, error) {
	if layout == nil || filepath.Base(layout.Directory) != "colab" {
		return nil, ErrDenied
	}
	if err := private(layout.Directory); err != nil {
		return nil, err
	}
	dir := filepath.Join(layout.Directory, "attach-slots")
	if err := private(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return &Slots{dir: dir, busy: map[string]chan struct{}{}, watches: map[*watch]bool{}}, nil
}

func (s *Slots) makeDir() error {
	if err := os.Mkdir(s.dir, 0700); err == nil {
		if err = syncDir(filepath.Dir(s.dir)); err != nil {
			return err
		}
	} else if !os.IsExist(err) {
		return err
	}
	return private(s.dir)
}

// Watch follows the attaches of one page. ended says whether one was unfinished
// at any time since Watch was called, and then the watch is over. It writes nothing.
func (s *Slots) Watch(page string) (ended func() bool, err error) {
	w := &watch{page: page}
	s.mu.Lock()
	s.watches[w] = true
	s.mu.Unlock()
	ended = func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.watches, w)
		return w.arrived
	}
	// What was staged before is on the disk by now; Stage tells of the rest.
	pending, err := s.Pending()
	if err != nil {
		ended()
		return nil, err
	}
	if slices.ContainsFunc(pending, func(p Pending) bool { return p.Page == page }) {
		s.arrives(page)
	}
	return ended, nil
}

func (s *Slots) arrives(page string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for w := range s.watches {
		w.arrived = w.arrived || w.page == page
	}
}

func validID(id string) bool {
	if len(id) != 32 || strings.ToLower(id) != id {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func (s *Slots) claim(ctx context.Context, id string, wait bool) (func(), error) {
	if !validID(id) {
		return nil, ErrInvalid
	}
	for ctx.Err() == nil {
		s.mu.Lock()
		done := s.busy[id]
		if done == nil {
			done = make(chan struct{})
			s.busy[id] = done
			s.mu.Unlock()
			return func() { s.mu.Lock(); delete(s.busy, id); close(done); s.mu.Unlock() }, nil
		}
		s.mu.Unlock()
		if !wait {
			return nil, ErrUnavailable
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-done:
		}
	}
	return nil, ctx.Err()
}

func (s *Slots) entries() ([]os.DirEntry, error) {
	if err := private(s.dir); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return os.ReadDir(s.dir)
}

func (s *Slots) ids() ([]string, error) {
	entries, err := s.entries()
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		if validID(e.Name()) {
			ids = append(ids, e.Name())
		}
	}
	return ids, nil
}

// An unpublished stage or an unreadable slot has no trusted record clock.
// The caller holds the allocation lock or the claim for this slot.
func (s *Slots) sweepOrphan(name string, now uint64) error {
	path := filepath.Join(s.dir, name)
	info, err := os.Lstat(path)
	if err != nil || !privateDir(info) || !aged(now, uint64(info.ModTime().UnixMilli()), shortAge) {
		return nil
	}
	if err := os.RemoveAll(path); err != nil {
		return err
	}
	return syncDir(s.dir)
}

func (s *Slots) load(id string) (*slot, error) {
	if !validID(id) {
		return nil, ErrInvalid
	}
	if err := private(s.dir); err != nil {
		return nil, err
	}
	x := &slot{dir: filepath.Join(s.dir, id)}
	raw, err := x.read("slot.json", model.AttachmentDescriptorBytes+4096)
	if err != nil {
		return nil, err
	}
	if json.Unmarshal(raw, &x.record, json.RejectUnknownMembers(true)) != nil || x.Version != 1 || !model.ValidGeneratedID(x.Page) || !model.ValidAttachmentLabels(x.Filename, "application/octet-stream") || x.Replaces != "" && !model.ValidGeneratedID(x.Replaces) {
		return nil, ErrInvalid
	}
	x.Legacy = nil
	if v := x.Sealed; v != nil {
		if v.Descriptor.Page != x.Page || v.Descriptor.Filename != x.Filename {
			return nil, ErrInvalid
		}
		if _, err = Freeze(v.Descriptor, v.Base, v.Transfer); err != nil {
			return nil, errors.Join(ErrInvalid, err)
		}
	} else if x.Done != nil {
		return nil, ErrInvalid
	}
	return x, nil
}

func (x *slot) read(name string, limit int64) ([]byte, error) {
	if err := private(x.dir); err != nil {
		return nil, err
	}
	dir, err := sys.OpenReadOnlyNoFollow(x.dir)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	f, err := sys.OpenEntryNoFollow(dir, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || !sys.FileOwnedByEffectiveUser(info) || info.Size() > limit {
		return nil, ErrInvalid
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(raw)) > limit {
		return nil, ErrInvalid
	}
	return raw, err
}

func (x *slot) write(name string, b []byte) error {
	if err := private(x.dir); err != nil {
		return err
	}
	f, err := os.CreateTemp(x.dir, "."+name+".*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err = os.Rename(tmp, filepath.Join(x.dir, name)); err != nil {
		return err
	}
	return syncDir(x.dir)
}

func (x *slot) save() error {
	raw, err := json.Marshal(x.record)
	if err != nil || len(raw) > model.AttachmentDescriptorBytes+4096 {
		return ErrInvalid
	}
	return x.write("slot.json", raw)
}

func (x *slot) remove(names ...string) error {
	if err := private(x.dir); err != nil {
		return err
	}
	for _, name := range names {
		if err := os.Remove(filepath.Join(x.dir, name)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return syncDir(x.dir)
}

func (x *slot) dispose() error {
	if err := private(x.dir); err != nil {
		return err
	}
	files, err := os.ReadDir(x.dir)
	if err != nil {
		return err
	}
	for _, e := range files {
		if e.IsDir() {
			return ErrDenied
		}
		if err = os.Remove(filepath.Join(x.dir, e.Name())); err != nil {
			return err
		}
	}
	if err = os.Remove(x.dir); err != nil {
		return err
	}
	return syncDir(filepath.Dir(x.dir))
}

func (x *slot) finish(now uint64) error {
	x.Done = &now
	if err := x.save(); err != nil {
		return err
	}
	return x.remove("source", "object")
}

func (x *slot) repairPending() bool { return x.Replaces != "" && x.Sealed != nil && !x.Repaired }

// Stage copies the caller's bounded source. Attach checks the digest the
// caller measured independently before it ever seals the copy.
func (s *Slots) Stage(page, filename, replaces string, source []byte, now uint64) (string, error) {
	if !model.ValidGeneratedID(page) || !model.ValidAttachmentLabels(filename, "application/octet-stream") || len(source) > model.AttachmentPlaintextBytes || replaces != "" && !model.ValidGeneratedID(replaces) {
		return "", ErrInvalid
	}
	s.allocate.Lock()
	defer s.allocate.Unlock()
	ids, err := s.ids()
	if err != nil {
		return "", err
	}
	used := 0
	for _, id := range ids {
		x, err := s.load(id)
		if err != nil || x.Done == nil || x.repairPending() {
			used++
		}
	}
	if used >= 16 {
		return "", ErrFull
	}
	if err = s.makeDir(); err != nil {
		return "", err
	}
	var nonce [16]byte
	rand.Read(nonce[:])
	id := hex.EncodeToString(nonce[:])
	// Publish the directory only once both files are durable. Pending and
	// maintenance scans cannot observe a half-created record.
	tmp, err := os.MkdirTemp(s.dir, stagePrefix)
	if err != nil {
		return "", err
	}
	x := slot{dir: tmp, record: record{Version: 1, Page: page, Filename: filename, Created: now, Replaces: replaces}}
	if err = x.write("source", source); err == nil {
		err = x.save()
	}
	if err == nil {
		err = os.Rename(tmp, filepath.Join(s.dir, id))
	}
	if err != nil {
		return "", errors.Join(err, x.dispose())
	}
	// Nobody knows the slot yet, so its file is not stored before this.
	s.arrives(page)
	return id, syncDir(s.dir)
}

// PageOf names the page a staged slot belongs to, in any state; false for
// an unknown or unreadable slot.
func (s *Slots) PageOf(id string) (string, bool) {
	if !validID(id) {
		return "", false
	}
	x, err := s.load(id)
	if err != nil {
		return "", false
	}
	return x.Page, true
}

// Staged reports whether a file for this page was staged under a Colab
// directory, in any state. It makes no directory. A copy that is just being
// made, or that cannot be read, may be one.
func Staged(colab, page string) (bool, error) {
	s := &Slots{dir: filepath.Join(colab, "attach-slots")}
	entries, err := s.entries()
	if err != nil {
		return true, err
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), stagePrefix) {
			return true, nil
		}
		if !validID(e.Name()) {
			continue
		}
		if x, err := s.load(e.Name()); err != nil || x.Page == page {
			return true, err
		}
	}
	return false, nil
}
