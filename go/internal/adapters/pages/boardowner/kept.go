package boardowner

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore/pagestore"
)

// A board that somebody keeps as a page stays where it is, and gets a mark that
// names the page. The mark comes first and the page after it. If the serve
// stops between them, the mark names a page that is not there: the board
// belongs to its conversation as before, and can be kept again.

var (
	ErrEmpty = errors.New("nothing is on this whiteboard")
	// ErrMark refuses what depends on a mark that cannot be read.
	ErrMark = errors.New("which page keeps this whiteboard cannot be read, so it stays as it is")
	errGone = errors.New("the page that kept this whiteboard was deleted")
)

// fate is what a mark says of a board, by whether its page is there.
type fate int

const (
	free  fate = iota // it goes with its conversation
	stays             // a page keeps it, or that cannot be known
	goes              // the page that kept it was deleted
)

func fateOf(m pagestore.Mark, there bool) fate {
	switch {
	case m.Unreadable, m.Page != "" && there:
		return stays
	case m.Made:
		return goes
	}
	return free
}

func (s *Set) there(ctx context.Context, page string) (bool, error) {
	if s.There == nil {
		return false, errors.New("nothing says which pages there are")
	}
	return s.There(ctx, page)
}

// Keep makes a page that keeps a board, and returns its ID, also with an error
// when only the mark that it was made is missing. make makes the page with the
// ID by. A board is kept once: whoever comes second gets the page of the first.
// The caller holds the lock that a page is made and deleted under.
func (s *Set) Keep(ctx context.Context, page, conversation, by string, make func(id string) error) (string, error) {
	s.keeping.Lock()
	defer s.keeping.Unlock()
	s.mu.Lock()
	b, err := s.open(ctx, name(page, conversation))
	s.mu.Unlock()
	if err != nil {
		return "", err
	}
	// Made in two steps, so a request that ends must not stop it between them.
	ctx = context.WithoutCancel(ctx)
	kept, err := s.reserve(ctx, b, by)
	if err != nil || kept != "" {
		return kept, err
	}
	if err = make(by); err != nil {
		return "", err
	}
	return by, b.mark(ctx, pagestore.Mark{Page: by, Made: true})
}

// reserve marks a board for a page, or returns the page that keeps it already.
func (s *Set) reserve(ctx context.Context, b *Board, by string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.page == nil || len(b.now.items) == 0 {
		return "", ErrEmpty
	}
	m := b.store.Kept(b.page)
	if m.Unreadable {
		return "", ErrMark
	}
	if m.Page != "" {
		there, err := s.there(ctx, m.Page)
		if err != nil {
			return "", err
		}
		switch fateOf(m, there) {
		case goes:
			return "", errGone
		case stays:
			if !m.Made {
				err = b.store.Keep(ctx, b.page, pagestore.Mark{Page: m.Page, Made: true})
			}
			return m.Page, err
		}
	}
	return "", b.store.Keep(ctx, b.page, pagestore.Mark{Page: by})
}

func (b *Board) mark(ctx context.Context, m pagestore.Mark) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.page == nil {
		return pagerecord.ErrNoPage
	}
	return b.store.Keep(ctx, b.page, m)
}

// Keeper names the page that keeps a board, or nothing.
func (s *Set) Keeper(ctx context.Context, page, conversation string) (string, error) {
	s.mu.Lock()
	b, err := s.open(ctx, name(page, conversation))
	s.mu.Unlock()
	if err != nil {
		return "", err
	}
	b.mu.Lock()
	var m pagestore.Mark
	if b.page != nil {
		m = b.store.Kept(b.page)
	}
	b.mu.Unlock()
	switch {
	case m.Unreadable:
		return "", ErrMark
	case m.Page == "" || m.Made:
		return m.Page, nil
	}
	there, err := s.there(ctx, m.Page)
	if err != nil || !there {
		return "", err
	}
	return m.Page, nil
}

// Delete removes the boards of a page that was just deleted, with their deleted
// things and keys: those of its conversations, and the one that it kept. A
// board that another page keeps stays.
func (s *Set) Delete(ctx context.Context, page string) error {
	s.keeping.Lock()
	defer s.keeping.Unlock()
	marks, err := s.store.Marks(ctx)
	if err != nil {
		return err
	}
	var unsure error
	err = s.delete(ctx, func(id string) bool {
		m := marks[id]
		if m.Page == page {
			return true
		}
		if !strings.HasPrefix(id, name(page, "")) {
			return false
		}
		if m.Page == "" {
			return !m.Unreadable
		}
		there, err := s.there(ctx, m.Page)
		if err != nil {
			unsure = fmt.Errorf("whiteboard %s stays: %w", id, err)
			return false
		}
		return fateOf(m, there) != stays
	})
	return errors.Join(err, unsure)
}
