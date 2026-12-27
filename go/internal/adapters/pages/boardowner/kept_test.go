package boardowner

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore/pagestore"
)

const keptID, otherID = "10000000-0000-4000-8000-000000008888", "10000000-0000-4000-8000-000000007777"

// space is which pages there are, for a set.
type space struct {
	mu    sync.Mutex
	pages []string
}

func (s *space) add(page string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pages = append(s.pages, page)
	return nil
}

func (s *space) drop(page string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pages = slices.DeleteFunc(s.pages, func(p string) bool { return p == page })
}

func (s *space) list() ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.pages), nil
}

func (s *space) has(_ context.Context, page string) (bool, error) {
	pages, err := s.list()
	return slices.Contains(pages, page), err
}

func drawnBoard(t *testing.T) (set *Set, pages *space, again func()) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "data")
	pages = &space{pages: []string{pageID}}
	set = openSet(t, root)
	set.There = pages.has
	ann, _ := set.tab(t, "ann", 0)
	must(t, ann.do(boxOps("a")))
	t.Cleanup(func() { set.Close() })
	return set, pages, func() {
		t.Helper()
		must(t, set.Close())
		again := openSet(t, root)
		set.store, set.boards, set.tended = again.store, again.boards, time.Time{}
	}
}

func (s *Set) things(t *testing.T) int {
	t.Helper()
	items, _, err := s.View(t.Context(), pageID, Chat)
	must(t, err)
	return len(items)
}

func (s *Set) clean(t *testing.T, pages *space, gone bool) {
	t.Helper()
	s.tended = time.Time{}
	must(t, s.Tend(t.Context(), time.UnixMilli(int64(start)), pages.list, func(_, _ string) bool { return gone }))
}

func TestAStopBetweenMarkAndPageLeavesTheBoardWithItsConversation(t *testing.T) {
	set, pages, again := drawnBoard(t)
	stop := errors.New("stopped")
	_, err := set.Keep(t.Context(), pageID, Chat, keptID, func(string) error {
		if set.things(t) != 1 {
			t.Fatal("the board was empty in between")
		}
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
	again()
	set.clean(t, pages, false)
	if keeper, err := set.Keeper(t.Context(), pageID, Chat); err != nil || keeper != "" || set.things(t) != 1 {
		t.Fatal(keeper, err)
	}
	// It can be kept again.
	got, err := set.Keep(t.Context(), pageID, Chat, otherID, func(string) error { return pages.add(otherID) })
	if err != nil || got != otherID {
		t.Fatal(got, err)
	}

	// A stop after the page was made: the board has its page.
	set, pages, again = drawnBoard(t)
	if _, err = set.Keep(t.Context(), pageID, Chat, keptID, func(string) error { return errors.Join(pages.add(keptID), stop) }); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	again()
	if got, err = set.Keep(t.Context(), pageID, Chat, otherID, func(string) error { t.Fatal("made twice"); return nil }); err != nil || got != keptID {
		t.Fatal(got, err)
	}
	pages.drop(pageID)
	must(t, set.Delete(t.Context(), pageID))
	if set.things(t) != 1 {
		t.Fatal("the kept board went with the old page")
	}
}

func TestTwoWhoKeepABoardAtOnceGetOnePage(t *testing.T) {
	set, pages, _ := drawnBoard(t)
	var made []string
	var got [8]string
	var all sync.WaitGroup
	for i := range got {
		all.Go(func() {
			by := keptID[:len(keptID)-1] + string(rune('0'+i))
			var err error
			got[i], err = set.Keep(t.Context(), pageID, Chat, by, func(string) error {
				made = append(made, by) // one at a time
				return pages.add(by)
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	for _, page := range got {
		if len(made) != 1 || page != made[0] {
			t.Fatal(got, made)
		}
	}
}

func TestAKeptBoardGoesWithItsPageAndNotWithTheOldOne(t *testing.T) {
	set, pages, again := drawnBoard(t)
	if _, err := set.Keep(t.Context(), pageID, "thread", keptID, nil); !errors.Is(err, ErrEmpty) {
		t.Fatal("an empty board was kept", err)
	}
	_, err := set.Keep(t.Context(), pageID, Chat, keptID, func(string) error { return pages.add(keptID) })
	must(t, err)
	again()
	set.clean(t, pages, true) // its thread was deleted long ago
	pages.drop(pageID)
	must(t, set.Delete(t.Context(), pageID))
	set.clean(t, pages, true)
	if set.things(t) != 1 {
		t.Fatal("the kept board went")
	}
	pages.drop(keptID)
	must(t, set.Delete(t.Context(), keptID))
	if left, err := set.store.Pages(t.Context()); err != nil || len(left) != 0 {
		t.Fatal(left, err)
	}
	if marks, err := set.store.Marks(t.Context()); err != nil || len(marks) != 0 {
		t.Fatal(marks, err)
	}

	// A stop between the deletion of the page and that of its board.
	set, pages, again = drawnBoard(t)
	_, err = set.Keep(t.Context(), pageID, Chat, keptID, func(string) error { return pages.add(keptID) })
	must(t, err)
	pages.drop(keptID)
	again()
	if _, err = set.Keep(t.Context(), pageID, Chat, otherID, nil); err == nil {
		t.Fatal("a deleted board was kept again")
	}
	set.clean(t, pages, false)
	if set.things(t) != 0 {
		t.Fatal("the board of the deleted page is still there")
	}
}

func TestNothingIsDeletedWhileAMarkCannotBeRead(t *testing.T) {
	set, pages, again := drawnBoard(t)
	b := set.boards[name(pageID, Chat)]
	must(t, set.store.Keep(t.Context(), b.page, pagestore.Mark{})) // it names no page
	again()
	pages.drop(pageID)
	must(t, set.Delete(t.Context(), pageID))
	set.clean(t, pages, true)
	if set.things(t) != 1 {
		t.Fatal("the board went")
	}
	if _, err := set.Keep(t.Context(), pageID, Chat, keptID, nil); !errors.Is(err, ErrMark) {
		t.Fatal(err)
	}
	if _, err := set.Check(t.Context()); !errors.Is(err, ErrMark) {
		t.Fatal("a backup says that all is well", err)
	}

	// Nor while nobody knows whether the page is there.
	set, pages, _ = drawnBoard(t)
	unsure := errors.New("the list cannot be read")
	_, _ = set.Keep(t.Context(), pageID, Chat, keptID, func(string) error { return unsure })
	set.There = func(context.Context, string) (bool, error) { return false, unsure }
	if err := set.Delete(t.Context(), pageID); !errors.Is(err, unsure) || set.things(t) != 1 {
		t.Fatal(err)
	}
}
