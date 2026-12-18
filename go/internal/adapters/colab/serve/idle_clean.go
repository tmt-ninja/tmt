package serve

import (
	"context"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
)

// Writes through the CLI and HTML saves compact a page as they land. Block
// edits in the browser do not, to stay fast, so the serve cleans a page once
// nobody has written to it for a while: at most one page a minute, under the
// same writer lock and access checks as every other compaction.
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
				s.idlePass(ctx, pages, time.Now())
			}
		}
	})
	return func() { <-done }
}

// idlePass visits the page that has waited longest, if any is due. It
// returns that page, for tests.
func (s *Server) idlePass(ctx context.Context, pages map[string]idlePage, now time.Time) string {
	if !s.admit() {
		return ""
	}
	defer s.admitted.Done()
	// A write in progress goes first; the next minute looks again.
	if !s.writer.TryLock() {
		return ""
	}
	defer s.writer.Unlock()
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
	v, err := s.owner.Read(ctx, id)
	if err != nil {
		return now.Add(idleLocked)
	}
	if idle < idleLocked && v.Locked() {
		return now.Add(idleAfter)
	}
	due, again := s.owner.CleanupDue(ctx, v, s.local, uint64(now.UnixMilli()))
	if due {
		s.hub.Lock()
		err = s.compactIdle(ctx, v, now)
		s.hub.Unlock()
		if err != nil {
			return now.Add(idleLocked)
		}
		_ = s.owner.Store.MarkCleaned(ctx, id, now.UnixMilli())
	}
	if again == 0 {
		return now.Add(24 * time.Hour)
	}
	return time.UnixMilli(int64(again))
}

// compactIdle holds the hub, so open tabs hear the change in order.
func (s *Server) compactIdle(ctx context.Context, v *page.View, now time.Time) error {
	v, _, announce, err := s.purgeDeletedAt(ctx, v, now)
	announce()
	if err != nil {
		return err
	}
	if _, err = s.owner.Compact(ctx, v, s.local, s.local.ID); err != nil {
		return err
	}
	s.announceCheckpoints(ctx, v.Conversations().PageID, s.local.ID)
	return nil
}
