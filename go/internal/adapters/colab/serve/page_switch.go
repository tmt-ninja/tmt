package serve

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/extstate"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// The owner turns the page store on for all block pages. It stops
// taking new ones by itself as soon as a page differs between the two files.
// See "Turning it on and off" in colab-v1.md.

const (
	pageStateName = "page-store.json"
	pageStateMax  = 64 << 10
	pageStateHint = "tmt colab settings"
	// keptAfterOff is how long earlier texts can still be wanted.
	keptAfterOff = 7 * 24 * time.Hour
	useEvery     = time.Hour
)

// PageStop says why the page store takes no new pages.
type PageStop struct {
	AtMS int64 `json:"atMs"`
	// Differs are answered from space.db; Waiting have text that could not be
	// written back, and are answered from the page store.
	Differs []string `json:"differs,omitempty"`
	Waiting []string `json:"waiting,omitempty"`
	// Compared says that every other page was compared after that.
	Compared bool `json:"compared"`
}

// PageStoreState is what a serve says about its page store, for settings and
// for the next serve. It holds no content.
type PageStoreState struct {
	UsedMS  int64     `json:"usedMs,omitempty"`
	Problem string    `json:"problem,omitempty"`
	Stopped *PageStop `json:"stopped,omitempty"`
}

type pageSwitch struct {
	moved          bool
	keep           bool // a failed signed read left a recovery copy in pages.db
	checkedBackups time.Time
	root           string
	since          uint64
	compare        atomic.Bool
	mu             sync.Mutex
	used           time.Time
	stopped        bool // by itself
	closed         bool // it is on and did not open
}

// pageStoreStopped tells open tabs that the owner has something to look at.
func (s *Server) pageStoreStopped() bool {
	s.switched.mu.Lock()
	defer s.switched.mu.Unlock()
	return s.switched.stopped || s.switched.closed
}

func pageStateFile(root string) (*extstate.Document, error) {
	return extstate.New(root, filepath.Join(root, "colab", pageStateName), pageStateMax, pageStateHint)
}

// ReadPageStoreState reads what the last serve said.
func ReadPageStoreState(root string) (n PageStoreState) {
	if doc, err := pageStateFile(root); err == nil {
		if raw, err := doc.Read(); err == nil && len(raw) > 0 && json.Unmarshal(raw, &n) != nil {
			return PageStoreState{}
		}
	}
	return n
}

func (s *Server) noteState(ctx context.Context, change func(*PageStoreState)) {
	doc, err := pageStateFile(s.switched.root)
	if err == nil {
		err = doc.Update(ctx, func(raw []byte) ([]byte, error) {
			var n PageStoreState
			if len(raw) > 0 && json.Unmarshal(raw, &n) != nil {
				n = PageStoreState{}
			}
			change(&n)
			return json.Marshal(n)
		})
	}
	if err != nil && ctx.Err() == nil {
		log.Printf("colab: %v", err)
	}
}

type switchSettings struct {
	PageStore uint64    `json:"pageStore"`
	Move      *PageMove `json:"pageMove"`
}

func (s switchSettings) needsRecoveryCopy() bool {
	return s.Move != nil && !s.Move.On && (s.Move.Check == nil || !s.Move.Check.Ready)
}

func readSwitch(root string) (switchSettings, error) {
	var settings switchSettings
	doc, err := extstate.New(root, filepath.Join(root, "colab", "settings.json"), 4096, pageStateHint)
	if err != nil {
		return settings, err
	}
	raw, err := doc.Read()
	if err == nil && len(raw) > 0 {
		err = json.Unmarshal(raw, &settings)
	}
	return settings, err
}

// PageStoreKey names the key file of the space's page store.
func PageStoreKey(root string) (pagestore.KeyFile, error) {
	key, err := colabstore.ReadKeyring(root)
	if err != nil {
		return pagestore.KeyFile{}, err
	}
	defer key.Close()
	return findPageKey(root, key.SpaceID())
}

func findPageKey(root, space string) (pagestore.KeyFile, error) {
	home, err := invoke.UserHomeDir()
	if err != nil {
		return pagestore.KeyFile{}, err
	}
	return pagestore.FindKeyFile(root, space, invoke.Getenv, home)
}

// PreparePageStore makes or checks the key before the owner turns the store on.
// Whiteboards have the same key, so it makes none while either file is there.
func PreparePageStore(root string) (pagestore.KeyFile, error) {
	key, err := PageStoreKey(root)
	if err != nil {
		return key, err
	}
	made, err := pagestore.AnyStore(root)
	if err != nil {
		return key, err
	}
	return key, key.Prepare(made)
}

// limitPages preserves the previous release's trial until its owner runs
// the checked switch. A completed move has no outside list.
func (s *Server) limitPages(ctx context.Context, store *pagestore.Store, set *pageowner.Set, since uint64) error {
	var outside map[string]bool
	if !s.switched.moved {
		catalog, err := s.Catalog(ctx)
		if err != nil {
			return err
		}
		var space []string
		for _, p := range catalog.Pages {
			space = append(space, p.ID)
		}
		outside, err = store.Begin(ctx, since, space)
		if err != nil {
			return err
		}
	}
	state := ReadPageStoreState(s.switched.root)
	if state.Problem != "" {
		s.noteState(ctx, func(n *PageStoreState) { n.Problem = "" })
	}
	var differs []string
	if state.Stopped != nil && uint64(state.Stopped.AtMS) >= since {
		s.switched.stopped = true
		s.switched.compare.Store(!state.Stopped.Compared)
		differs = state.Stopped.Differs
	} else if state.Stopped != nil {
		s.noteState(ctx, func(n *PageStoreState) { n.Stopped = nil })
	}
	set.Admit(func(id string) bool {
		s.switched.mu.Lock()
		defer s.switched.mu.Unlock()
		return !s.switched.stopped && !outside[id]
	}, differs)
	return nil
}

// pageProblem notes what went wrong. From a page that differs, or cannot be
// written back, until the owner turns the store on again no new page comes in.
func (s *Server) pageProblem(err error) {
	log.Printf("colab: %v", err)
	var p *pageowner.Problem
	if !errors.As(err, &p) {
		return
	}
	// Anything else, such as a full disk, is over with the next start.
	waits := errors.Is(err, page.ErrNotWrittenBack) && (errors.Is(err, pageowner.ErrDiffers) || errors.Is(err, colabstore.ErrCapacity))
	if !waits && !errors.Is(err, pageowner.ErrDiffers) && !errors.Is(err, pagestore.ErrSealed) {
		return
	}
	s.switched.mu.Lock()
	s.switched.stopped = true
	s.switched.mu.Unlock()
	s.noteState(context.Background(), func(n *PageStoreState) {
		if n.Stopped == nil || uint64(n.Stopped.AtMS) < s.switched.since {
			n.Stopped = &PageStop{AtMS: time.Now().UnixMilli()}
			s.switched.compare.Store(true)
		}
		list := &n.Stopped.Differs
		if waits {
			list = &n.Stopped.Waiting
		}
		if !slices.Contains(*list, p.Page) {
			*list = append(*list, p.Page)
		}
	})
}

// compareDue compares every page once after the first that differed. The ones
// that differ as well go back to space.db.
func (s *Server) compareDue(ctx context.Context) {
	if !s.switched.compare.Swap(false) {
		return
	}
	ids, err := s.owner.Pages.Pages(ctx)
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		_, e := s.owner.Read(ctx, id) // what differs reports itself
		err = errors.Join(err, e)
	}
	if err != nil {
		log.Printf("colab: not every page could be compared: %v", err)
		return
	}
	s.noteState(ctx, func(n *PageStoreState) {
		if n.Stopped != nil {
			n.Stopped.Compared = true
		}
	})
}

// noteUse keeps the time from which earlier texts are kept after turning off.
func (s *Server) noteUse(ctx context.Context, now time.Time) {
	if s.switched.since == 0 || now.Sub(s.switched.used) < useEvery {
		return
	}
	s.switched.used = now
	s.noteState(ctx, func(n *PageStoreState) { n.UsedMS = now.UnixMilli() })
}

// endPageStore removes the file of a page store that has been off for a while.
// space.db has all of its content. What differed is kept for the owner to see.
func (s *Server) endPageStore(ctx context.Context, now time.Time) {
	if s.switched.root == "" || s.switched.since > 0 || s.switched.keep {
		return
	}
	path := filepath.Join(s.switched.root, "colab", pagestore.DatabaseName)
	if _, err := os.Lstat(path); err != nil {
		return
	}
	state := ReadPageStoreState(s.switched.root)
	if state.UsedMS == 0 {
		s.noteState(ctx, func(n *PageStoreState) { n.UsedMS = now.UnixMilli() })
		return
	}
	if state.Stopped != nil || now.Sub(time.UnixMilli(state.UsedMS)) < keptAfterOff {
		return
	}
	if left, err := s.owner.Store.Unwritten(ctx); err != nil || len(left) > 0 {
		return
	}
	for _, name := range []string{path + "-wal", path + "-shm", path, filepath.Join(s.switched.root, "colab", pageStateName)} {
		if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("colab: %v", err)
			return
		}
	}
}
