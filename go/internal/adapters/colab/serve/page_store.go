package serve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
)

// What is done in an open tab goes to the page store first and is written back
// to space.db after a pause, or after a while of steady typing. See "The page
// store" in colab-v1.md.
const (
	writeBackIdle = 5 * time.Second
	writeBackMost = 30 * time.Second
	writeBackPoll = time.Second
	// turnFor is how long what is typed waits for a command that read the page
	// and is about to write it.
	turnFor = 2 * time.Second
)

type typedPages struct {
	mu    sync.Mutex
	tells []func(context.Context) // what open tabs have not been told yet
	turns map[string]func()       // resumes a page that a command is about to write
}

// startPages opens the page store if it is on, and also when a former serve
// left text only there. Then it has to open: going on with space.db would hide
// that something is missing.
func (s *Server) startPages(ctx context.Context, root string, copy ...opening) error {
	if len(copy) > 0 && copy[0].share {
		return s.startShare(ctx, root)
	}
	if len(copy) > 0 && !copy[0].move {
		return s.startCopy(ctx, root, copy[0])
	}
	// The exclusive serve lock means no automatic backup is in progress.
	if err := expireMoveBackups(root, time.Now()); err != nil {
		log.Printf("colab: could not clean up page-store backups: %v", err)
	}
	if len(copy) > 0 {
		return nil
	}
	unwritten, err := s.owner.Store.Unwritten(ctx)
	if err != nil {
		return err
	}
	s.switched.root = root
	since, report := uint64(0), pageowner.ForTests
	if report == nil {
		settings, err := readSwitch(root)
		if err != nil {
			// Default to the signed store. A broken setting is not the
			// owner's consent to expire the other database.
			log.Printf("colab: cannot read settings, using defaults: %v", err)
			s.switched.root = ""
			settings = switchSettings{}
		}
		s.switched.moved = settings.Move != nil && settings.Move.On && settings.Move.AtMS == settings.PageStore
		s.switched.keep = settings.needsRecoveryCopy()
		since, report = settings.PageStore, s.pageProblem
	}
	s.switched.since = since
	on := pageowner.ForTests != nil || since > 0
	if !on && len(unwritten) == 0 {
		s.endPageStore(ctx, time.Now())
		return nil
	}
	var store *pagestore.Store
	var key pagestore.KeyFile
	if s.switched.moved || len(unwritten) > 0 {
		// Open can create a fresh store. It must never stand in for the
		// verified one or for the only copy of acknowledged typing.
		_, err = os.Lstat(filepath.Join(root, "colab", pagestore.DatabaseName))
	}
	if err == nil {
		store, key, err = openPages(ctx, root, s.Space())
	}
	switch {
	case err == nil:
	case len(unwritten) > 0:
		return fmt.Errorf("%d pages have text that only the page store has, and it does not open: %w", len(unwritten), err)
	case key.Given:
		return err
	default:
		report(err)
		s.switched.closed = true
		s.noteState(ctx, func(n *PageStoreState) { n.Problem = err.Error() })
		return nil
	}
	set := pageowner.NewSet(store, s.owner, unwritten, report)
	if since > 0 {
		if err = s.limitPages(ctx, store, set, since); err != nil {
			return errors.Join(err, store.Close())
		}
	}
	s.owner.Pages = &page.Pages{Local: store, Set: set, Writer: s.local, Wrote: s.wrote, Shortened: s.shortened}
	for _, id := range unwritten {
		err := s.owner.WriteBack(ctx, id)
		if errors.Is(err, colabpage.ErrNoPage) {
			return err
		}
		if err != nil {
			report(&pageowner.Problem{Page: id, Err: err}) // it is tried again, and stays readable in the page store
		}
	}
	if !on {
		if left, err := s.owner.Store.Unwritten(ctx); err != nil {
			return err
		} else if len(left) > 0 {
			return fmt.Errorf("%d pages still need write-back", len(left))
		}
		return s.closePages()
	}
	return nil
}

// startCopy opens the page store of a copied space, where nothing may go wrong.
// With the store closed again, every page is read from space.db.
func (s *Server) startCopy(ctx context.Context, root string, c opening) error {
	unwritten, err := s.owner.Store.Unwritten(ctx)
	if err != nil {
		return err
	}
	if c.key == nil {
		if len(unwritten) > 0 {
			return fmt.Errorf("%d pages have text that only the page store has, and it is not open", len(unwritten))
		}
		return nil
	}
	store, _, err := openPages(ctx, root, s.Space(), c)
	if err != nil {
		return err
	}
	// Whoever restores the copy starts with nobody else on its pages.
	if err = store.ForgetGuests(ctx); err != nil {
		return errors.Join(err, store.Close())
	}
	var wrong error
	report := func(err error) { wrong = errors.Join(wrong, err) }
	s.owner.Pages = &page.Pages{Local: store, Set: pageowner.NewSet(store, s.owner, unwritten, report), Writer: s.local}
	for _, id := range unwritten {
		if err := s.owner.WriteBack(ctx, id); err != nil {
			return err
		}
	}
	// Reading a page brings the page store to what space.db has, and compares.
	kept, err := store.Pages(ctx)
	if err != nil {
		return err
	}
	catalog, err := s.Catalog(ctx)
	if err != nil {
		return err
	}
	for _, p := range catalog.Pages {
		if !slices.Contains(kept, p.ID) {
			continue
		}
		if _, err := s.owner.Read(ctx, p.ID); err != nil {
			return err
		}
	}
	return errors.Join(wrong, s.closePages())
}

// closePages writes everything back and closes the page store. What cannot be
// written back stays there, and space.db says so.
func (s *Server) closePages() error {
	if s.owner.Pages == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var err error
	for _, id := range s.owner.Pages.Due(time.Now(), 0, 0) {
		err = errors.Join(err, s.owner.WriteBack(ctx, id))
	}
	err = errors.Join(err, s.owner.Pages.Close())
	clear(s.owner.Pages.Writer.Seed[:])
	s.owner.Pages = nil
	return err
}

func (s *Server) writeBackLoop(ctx context.Context) func() {
	done := make(chan struct{})
	if s.owner.Pages == nil {
		close(done)
		return func() {}
	}
	// The same timer-started worker as watchRelease.
	time.AfterFunc(0, func() {
		defer close(done)
		ticker := time.NewTicker(writeBackPoll)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.closed:
				return
			case <-ticker.C:
				s.compareDue(ctx)
				for _, id := range s.owner.Pages.Due(time.Now(), writeBackIdle, writeBackMost) {
					s.writeBack(ctx, id)
				}
			}
		}
	})
	return func() { <-done }
}

// writeBack also keeps the page's signed history short, as after any edit.
func (s *Server) writeBack(ctx context.Context, id string) {
	if !s.admit() {
		return
	}
	defer s.admitted.Done()
	if err := s.owner.WriteBack(ctx, id); err != nil {
		s.owner.Pages.Report(&pageowner.Problem{Page: id, Err: err})
		return
	}
	s.writer.Lock()
	defer s.writer.Unlock()
	s.hub.Lock()
	s.announceWritten(ctx)
	s.hub.Unlock()
	s.combineTails(ctx, id)
}

// wrote keeps a write-back for the tabs that read signed updates.
func (s *Server) wrote(p *page.Publication) {
	s.tellNext(func(ctx context.Context) {
		updates, writer, err := p.Updates()
		if err != nil {
			s.disconnect(p.Manifest().PageID)
			return
		}
		s.sendUpdates(ctx, p.Manifest(), updates, writer, false)
	})
}

// folded keeps the notice of a checkpoint that made room for a write.
func (s *Server) folded(cp colabstore.Envelope) {
	s.tellNext(func(ctx context.Context) { s.notifyCheckpoint(ctx, cp) })
}

// tellNext runs under locks of every kind, so the next announcement or the
// timer does the telling.
func (s *Server) tellNext(tell func(context.Context)) {
	s.typed.mu.Lock()
	s.typed.tells = append(s.typed.tells, tell)
	s.typed.mu.Unlock()
	time.AfterFunc(0, func() {
		s.hub.Lock()
		defer s.hub.Unlock()
		s.announceWritten(context.Background())
	})
}

// shortened has the tabs of a page catch up again, as after any discard.
func (s *Server) shortened(id string) {
	time.AfterFunc(0, func() {
		s.hub.Lock()
		defer s.hub.Unlock()
		s.disconnect(id)
	})
}

// announceWritten sends what was written back or combined so far, in order and before anything
// that this device signed later. The caller holds the hub.
func (s *Server) announceWritten(ctx context.Context) {
	s.typed.mu.Lock()
	list := s.typed.tells
	s.typed.tells = nil
	s.typed.mu.Unlock()
	for _, tell := range list {
		tell(ctx)
	}
}

// pause lets an edit of space.db take its turn on a page: what is typed
// meanwhile waits until resume.
func (s *Server) pause(id string) (resume func()) {
	if s.owner.Pages == nil {
		return func() {}
	}
	return s.owner.Pages.Pause(id)
}

// onlyTyped reports whether a button's edit can go on although the page moved:
// what people typed meanwhile does not concern it. Turning a page into another
// kind does not go on, because it takes the text away.
func (s *Server) onlyTyped(f frame, revision string) bool {
	return s.owner.Pages != nil && f.Action != "page.convert" && f.Action != "page.revert" && s.owner.Pages.OnlyTyped(f.Page, f.Expected, revision)
}

func (s *Server) unwritten(id string) bool {
	return s.owner.Pages != nil && s.owner.Pages.IsUnwritten(id)
}

const settlePath = local + "page-settle"

// settleLocal has the newest text of every page written back before a command
// reads space.db beside the serve that has it. about, if any, is the page that
// the command is about to write: it gets its new key first if one is due, and also waits for
// what the command is about to write.
func settleLocal(ctx context.Context, root, exe, about string) error {
	raw, err := json.Marshal(object{"version": 1, "page": about})
	if err != nil {
		return err
	}
	code, reply, err := Post(ctx, root, settlePath, raw)
	if errors.Is(err, ErrNotServing) {
		// A serve ended without writing back. Opening the space as its owner does.
		s, err := openOwner(ctx, root, exe, false)
		if errors.Is(err, colabstore.ErrAlreadyServing) {
			return ErrUnavailable
		}
		if err != nil {
			return err
		}
		return s.release()
	}
	if err == nil && code != http.StatusOK {
		var refused struct{ Code string }
		if json.Unmarshal(reply, &refused) == nil && refused.Code == page.ErrKeyStuck.Error() {
			return fmt.Errorf("%w: page %s could not be updated and takes no edits for now", page.ErrKeyStuck, about)
		}
		err = ErrUnavailable
	}
	return err
}

// settle answers settleLocal.
func (s *Server) settle(ctx context.Context, id string) error {
	if id != "" {
		if _, err := s.freshKey(ctx, id); err != nil {
			log.Printf("colab: %v", err)
			return codedError{http.StatusConflict, page.ErrKeyStuck.Error(), err}
		}
	}
	if s.owner.Pages == nil {
		return nil
	}
	if id != "" {
		s.takeTurn(id)
	}
	for _, id := range s.owner.Pages.Due(time.Now(), 0, 0) {
		if err := s.owner.WriteBack(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// takeTurn pauses a page until the command's write arrives, or for a moment.
func (s *Server) takeTurn(id string) {
	resume := s.pause(id)
	time.AfterFunc(turnFor, resume)
	s.endTurn(id)
	s.typed.mu.Lock()
	defer s.typed.mu.Unlock()
	if s.typed.turns == nil {
		s.typed.turns = map[string]func(){}
	}
	s.typed.turns[id] = resume
}

func (s *Server) endTurn(id string) {
	s.typed.mu.Lock()
	resume := s.typed.turns[id]
	delete(s.typed.turns, id)
	s.typed.mu.Unlock()
	if resume != nil {
		resume()
	}
}
