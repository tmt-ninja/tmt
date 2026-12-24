package serve

import (
	"cmp"
	"context"
	"errors"
	"log"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// Writes through the CLI and HTML saves compact a page as they land. Block
// edits in the browser do not, to stay fast, so the serve cleans a page once
// nobody has written to it for a while, at most one page a minute. Reading and
// encoding a large page takes seconds, so that happens on a decoder of its
// own with no lock held. The writer lock covers only the commits, which
// refuse a page that moved or was shared meanwhile; a later pass tries again.
const (
	idlePoll  = time.Minute
	idleAfter = 5 * time.Minute
	// An unreleased edit lock means someone is mid-edit, until it has been
	// silent this long: a holder that died never releases it.
	idleLocked = time.Hour
)

// idlePage is what the cleaner knows about a page since the serve started.
type idlePage struct {
	revision string
	since    time.Time // first seen at this revision
	next     time.Time // not to be read before; zero until it was read once
}

func (s *Server) idleLoop(ctx context.Context) func() {
	done := make(chan struct{})
	// The same timer-started worker as watchRelease.
	time.AfterFunc(0, func() {
		defer close(done)
		s.tendPages(ctx, time.Now())
		ticker := time.NewTicker(idlePoll)
		defer ticker.Stop()
		pages := map[string]idlePage{}
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.closed:
				return
			case <-ticker.C:
				s.owner.Decoder.CloseIdle(time.Now().Add(-idleAfter))
				s.tendPages(ctx, time.Now())
				s.idlePass(ctx, pages, time.Now())
			}
		}
	})
	return func() { <-done }
}

// tendPages removes what is past its time from the page store. An archived page
// is still a page: it comes back with its trash.
func (s *Server) tendPages(ctx context.Context, now time.Time) {
	if s.switched.root != "" && now.Sub(s.switched.checkedBackups) >= useEvery {
		s.switched.checkedBackups = now
		if err := expireMoveBackups(s.switched.root, now); err != nil {
			log.Printf("colab: %v", err)
		}
	}
	if s.owner.Pages == nil {
		s.endPageStore(ctx, now)
		return
	}
	s.noteUse(ctx, now)
	s.owner.Pages.Tend(ctx, now, func() ([]string, error) {
		c, err := s.owner.Store.Catalog(ctx, s.owner.Key)
		if err != nil {
			return nil, err
		}
		var ids []string
		for _, p := range c.Pages {
			ids = append(ids, p.ID)
		}
		return ids, nil
	})
}

// idlePass visits the page that has waited longest, if any is due. It
// returns that page, for tests.
func (s *Server) idlePass(ctx context.Context, pages map[string]idlePage, now time.Time) string {
	if !s.admit() {
		return ""
	}
	defer s.admitted.Done()
	catalog, err := s.Catalog(ctx)
	if err != nil {
		return ""
	}
	listed, pick := map[string]bool{}, ""
	for _, row := range catalog.Pages {
		if row.Revision == "" || row.Archived {
			continue
		}
		listed[row.ID] = true
		known := pages[row.ID]
		if known.revision != row.Revision {
			pages[row.ID] = idlePage{revision: row.Revision, since: now}
			continue
		}
		if now.Sub(known.since) < idleAfter || now.Before(known.next) {
			continue
		}
		if pick == "" || known.since.Before(pages[pick].since) {
			pick = row.ID
		}
	}
	for id := range pages {
		if !listed[id] {
			delete(pages, id)
		}
	}
	if pick == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 4*colabdecoder.Deadline)
	defer cancel()
	visited := pages[pick]
	visited.next = s.cleanIdle(ctx, pick, now, now.Sub(visited.since))
	pages[pick] = visited
	return pick
}

// cleanIdle compacts one idle page when that frees something, and returns
// when an unchanged page is worth reading again.
func (s *Server) cleanIdle(ctx context.Context, id string, now time.Time, idle time.Duration) time.Time {
	decoder, err := colabdecoder.NewOwner(s.exe)
	if err != nil {
		return now.Add(idleLocked)
	}
	// A full page is combined below, so its purge does not make room first.
	noRoom := func(context.Context, string) error { return colabstore.ErrCapacity }
	o := &page.Owner{Store: s.owner.Store, Key: s.owner.Key, Decoder: decoder, Pages: s.owner.Pages, Room: noRoom}
	_ = s.owner.Store.Recount(ctx, id)
	v, err := o.Read(ctx, id)
	if err != nil {
		return now.Add(idleLocked)
	}
	if idle < idleLocked && v.Locked() {
		return now.Add(idleAfter)
	}
	due, again := o.CleanupDue(ctx, v, s.local, uint64(now.UnixMilli()))
	if due {
		if err := s.compactIdle(ctx, o, v, id, now); err != nil {
			return now.Add(idleAfter)
		}
		_ = s.owner.Store.MarkCleaned(ctx, id, now.UnixMilli())
	}
	if again == 0 {
		return now.Add(24 * time.Hour)
	}
	return time.UnixMilli(int64(again))
}

func (s *Server) compactIdle(ctx context.Context, o *page.Owner, v *page.View, id string, now time.Time) error {
	if changed, err := s.freshKey(ctx, id); err != nil {
		return err
	} else if changed {
		if v, err = o.Read(ctx, id); err != nil {
			return err
		}
	}
	purge, err := o.PreparePurge(ctx, v, s.local, colabmodel.NewGeneratedID(), uint64(now.UnixMilli()))
	if err != nil && !errors.Is(err, colabstore.ErrCapacity) {
		return err
	}
	if purge != nil {
		if err := s.commitIdle(func() error {
			if err := o.CommitPurge(ctx, purge); err != nil {
				return err
			}
			s.announce(ctx, purge)
			return nil
		}); err != nil {
			return err
		}
		if v, err = o.Read(ctx, id); err != nil {
			return err
		}
	}
	streams := v.DueTails(s.local)
	if !slices.Contains(streams, s.local.ID) {
		streams = slices.Insert(streams, 0, s.local.ID)
	}
	// One device's changes that cannot be combined do not keep the others.
	var failed error
	for i, stream := range streams {
		if i > 0 {
			if v, err = o.Read(ctx, id); err != nil {
				return err
			}
		}
		compaction, err := o.PrepareCompact(ctx, v, s.local, stream)
		if err == nil && compaction.Merged > 0 {
			err = s.commitIdle(func() error {
				if err := o.CommitCompact(ctx, compaction); err != nil {
					return err
				}
				s.announceCheckpoints(ctx, id, stream)
				return nil
			})
		}
		failed = cmp.Or(failed, err)
	}
	return failed
}

// commitIdle holds the locks a write holds, so open tabs hear each change in
// order with every other.
func (s *Server) commitIdle(commit func() error) error {
	s.writer.Lock()
	defer s.writer.Unlock()
	s.hub.Lock()
	defer s.hub.Unlock()
	return commit()
}
