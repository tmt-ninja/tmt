package boardowner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// Set has the owners of a space's boards.
type Set struct {
	mu     sync.Mutex
	store  *pagestore.Store
	boards map[string]*Board
	tended time.Time
	// keeping lets nobody delete boards while one gets its page.
	keeping sync.Mutex
	// There says whether the space has a page. Whoever keeps or deletes boards sets it.
	There func(ctx context.Context, page string) (bool, error)
}

func NewSet(store *pagestore.Store) *Set { return &Set{store: store, boards: map[string]*Board{}} }

// Chat names the board of a page's Chat. Every other board has its thread's ID.
const Chat = "chat"

func name(page, conversation string) string { return page + "/" + conversation }

// Join opens a connection to a conversation's board. See Board.join.
func (s *Set) Join(ctx context.Context, page, conversation string, sub Sub, fresh bool, from uint64) (*Board, *Sub, Joined, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := s.open(ctx, name(page, conversation))
	if err != nil {
		return nil, nil, Joined{}, err
	}
	joined, j, err := b.join(ctx, sub, fresh, from)
	return b, joined, j, err
}

// View is a conversation's board now. It is never changed.
func (s *Set) View(ctx context.Context, page, conversation string) (colabschema.Board, uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := s.open(ctx, name(page, conversation))
	if err != nil {
		return nil, 0, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.now.items, b.now.revision, nil
}

// File reads a picture of a conversation's board.
func (s *Set) File(ctx context.Context, page, conversation, id string) (kind string, value []byte, err error) {
	s.mu.Lock()
	b, err := s.open(ctx, name(page, conversation))
	s.mu.Unlock()
	if err != nil {
		return "", nil, err
	}
	return b.File(ctx, id)
}

func (s *Set) open(ctx context.Context, id string) (*Board, error) {
	if b := s.boards[id]; b != nil {
		return b, nil
	}
	b := &Board{store: s.store, id: id, subs: map[*Sub]bool{}}
	if err := b.load(ctx); err != nil {
		return nil, err
	}
	s.boards[id] = b
	return b, nil
}

// Remove ends a device's access to every board, also for a change on its way.
func (s *Set) Remove(ctx context.Context, device string) (err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, b := range s.boards {
		b.mu.Lock()
		b.end(func(s *Sub) bool { return s.Device == device })
		if b.page != nil && b.page.Devices[device] {
			delete(b.page.Devices, device)
			err = errors.Join(err, b.store.Admit(ctx, b.page, device, false))
		}
		b.mu.Unlock()
	}
	return err
}

// Tend removes the boards of pages and threads that are gone, and what is older than it
// may be, once an hour. Boards that nobody has open leave the memory.
func (s *Set) Tend(ctx context.Context, now time.Time, list func() ([]string, error), gone func(page, conversation string) bool) error {
	s.mu.Lock()
	due := now.Sub(s.tended) >= time.Hour
	if due {
		s.tended = now
	}
	s.mu.Unlock()
	if !due {
		return nil
	}
	if err := s.dropGone(ctx, list, gone); err != nil {
		return err
	}
	at := uint64(now.UnixMilli())
	if err := s.dropLoose(ctx, at); err != nil {
		return err
	}
	// Nobody waits for the cleaning: it holds no board and works in small steps.
	if err := s.store.Expire(ctx, at); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, b := range s.boards {
		b.mu.Lock()
		if len(b.subs) == 0 {
			delete(s.boards, id)
		} else if b.page != nil {
			writers, err := b.store.Recount(ctx, b.page)
			if err != nil {
				b.mu.Unlock()
				return err
			}
			b.page.Writers = writers
			if len(b.now.changes) > 0 {
				b.now.changes = trim(b.now.changes, at)
			}
			b.end(func(s *Sub) bool { _, known := writers[s.Writer]; return s.Writer != "" && !known && !s.fresh })
		}
		b.mu.Unlock()
	}
	return nil
}

// dropGone removes the boards of pages and threads that are gone, unless a page
// that is there keeps them, and those whose page was deleted.
func (s *Set) dropGone(ctx context.Context, list func() ([]string, error), gone func(page, conversation string) bool) error {
	s.keeping.Lock()
	defer s.keeping.Unlock()
	// The boards first: one of a page that is made after the list stays.
	before, err := s.store.Pages(ctx)
	if err != nil {
		return err
	}
	marks, err := s.store.Marks(ctx)
	if err != nil {
		return err
	}
	pages, err := list()
	if err != nil {
		return err
	}
	return s.delete(ctx, func(id string) bool {
		if !slices.Contains(before, id) {
			return false
		}
		switch fateOf(marks[id], slices.Contains(pages, marks[id].Page)) {
		case stays:
			return false
		case goes:
			return true
		}
		page, conversation, _ := strings.Cut(id, "/")
		return !slices.Contains(pages, page) || gone(page, conversation)
	})
}

// dropLoose removes the pictures that no board needs any longer.
func (s *Set) dropLoose(ctx context.Context, at uint64) error {
	ids, err := s.store.WithFiles(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		s.mu.Lock()
		b, err := s.open(ctx, id)
		s.mu.Unlock()
		if err != nil {
			return err
		}
		b.mu.Lock()
		loose, err := b.loose(ctx, at)
		if err == nil {
			err = s.store.DropFiles(ctx, b.page, loose...)
		}
		b.mu.Unlock()
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Set) delete(ctx context.Context, which func(string) bool) error {
	stored, err := s.store.Pages(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	for id, b := range s.boards {
		if which(id) {
			b.mu.Lock()
			b.end(func(*Sub) bool { return true })
			b.mu.Unlock()
			delete(s.boards, id)
		}
	}
	s.mu.Unlock()
	stored = slices.DeleteFunc(stored, func(id string) bool { return !which(id) })
	if len(stored) == 0 {
		return nil
	}
	return s.store.Delete(ctx, stored...)
}

// Check reads every board with its pictures, and names them.
func (s *Set) Check(ctx context.Context) ([]string, error) {
	stored, err := s.store.Pages(ctx)
	ids := []string{}
	for _, id := range stored {
		if err != nil {
			break
		}
		b := &Board{store: s.store, id: id}
		if err = b.load(ctx); err == nil {
			err = b.checkFiles(ctx)
		}
		if err == nil && b.page != nil && b.store.Kept(b.page).Unreadable {
			err = fmt.Errorf("whiteboard %s: %w", id, ErrMark)
		}
		// A kill between the making of a board and its first change leaves an
		// empty one, which the next change goes on from.
		if b.now.revision > 1 {
			ids = append(ids, id)
		}
	}
	return ids, err
}

// Hold keeps the boards as they are now, to copy them.
func (s *Set) Hold(ctx context.Context) (*colabstore.Moment, pagestore.KeyFile, error) {
	return s.store.Hold(ctx)
}

func (s *Set) Close() error { return s.store.Close() }

// Has reports whether a page has a board, or somebody has one of it open.
func (s *Set) Has(ctx context.Context, page string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id := range s.boards {
		if of, _, _ := strings.Cut(id, "/"); of == page {
			return true, nil
		}
	}
	return s.store.BoardOf(ctx, page)
}
