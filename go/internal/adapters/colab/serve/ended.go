package serve

import (
	"cmp"
	"context"
	"errors"
	"log"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

// Ending a device or a link is one short write. This worker signs what the
// removal still owes the log, and does nothing else: a page changes its key
// when somebody next writes to it. What is left to do is read from the store,
// so a restart goes on where the last run stopped.
const (
	endedRetry    = 10 * time.Second
	endedRetryCap = time.Hour
)

// nudgeEnded asks the worker to look again.
func (s *Server) nudgeEnded() {
	select {
	case s.endedDue <- struct{}{}:
	default:
	}
}

func (s *Server) endedLoop(ctx context.Context) func() {
	done := make(chan struct{})
	// The same timer-started worker as watchRelease.
	time.AfterFunc(0, func() {
		defer close(done)
		wait := endedRetry
		var retry <-chan time.Time
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.closed:
				return
			case <-s.endedDue:
				wait = endedRetry
			case <-retry:
			}
			retry = nil
			if s.endedPass(ctx) != nil {
				retry = time.After(wait)
				wait = min(wait*2, endedRetryCap)
			}
		}
	})
	return func() { <-done }
}

// endedPass signs every removal that is not in the log yet. One that cannot be
// signed holds up no other, and stays in force without its statement.
func (s *Server) endedPass(ctx context.Context) error {
	list, err := s.owner.Store.Unsigned(ctx, s.owner.Key)
	if err != nil {
		return err
	}
	for _, e := range list {
		if one := s.signEnded(ctx, e); one != nil {
			err = errors.Join(err, one)
			log.Printf("colab: the signed record of a removal is not complete yet: %v", one)
		}
	}
	return err
}

// signEnded gives the pages that do not fit into the statement new keys first,
// one page at a time, so that nobody's edit waits for more than one of them.
func (s *Server) signEnded(ctx context.Context, e colabstore.Ended) error {
	stuck := map[string]bool{}
	var problems error
	for {
		var over []colabstore.PageCuts
		err := s.step(func() (err error) {
			over, err = s.owner.Store.SignEnd(ctx, s.owner.Key, e)
			if err == nil {
				s.hub.Lock()
				defer s.hub.Unlock()
				s.refreshPeers(ctx, "", "", s.openPages()...)
			}
			return err
		})
		if !errors.Is(err, colabstore.ErrCapacity) {
			return err
		}
		slices.SortStableFunc(over, func(a, b colabstore.PageCuts) int { return cmp.Compare(b.Cuts, a.Cuts) })
		cuts := 0
		for _, p := range over {
			cuts += p.Cuts
		}
		left := cuts
		for _, p := range over {
			if left <= colabstore.StatementCuts {
				break
			}
			if stuck[p.Page] {
				continue
			}
			var changed bool
			one := s.step(func() (err error) {
				defer s.pause(p.Page)()
				changed, err = s.owner.FreshKey(ctx, p.Page)
				return err
			})
			if errors.Is(one, errStopping) {
				return one
			}
			if one != nil || !changed {
				stuck[p.Page] = true
				problems = errors.Join(problems, one)
				continue
			}
			left -= p.Cuts
		}
		if left == cuts {
			return errors.Join(err, problems)
		}
	}
}

var errStopping = errors.New("the serve is stopping")

// step runs one transaction of the worker as an admitted writer.
func (s *Server) step(do func() error) error {
	if !s.admit() {
		return errStopping
	}
	defer s.admitted.Done()
	s.writer.Lock()
	defer s.writer.Unlock()
	return do()
}

// freshKey is the owner's, for a caller that does not hold the writer.
func (s *Server) freshKey(ctx context.Context, page string) (bool, error) {
	if due, err := s.owner.Store.KeyDue(ctx, page); err != nil || !due {
		return false, err
	}
	s.writer.Lock()
	defer s.writer.Unlock()
	defer s.pause(page)()
	return s.owner.FreshKey(ctx, page)
}

// openPages lists the pages that tabs have open: a signed removal concerns all
// of them, since what they send next has to know it. The caller holds the hub.
func (s *Server) openPages() []string {
	var pages []string
	for p := range s.peers {
		pages = append(pages, p.scope.Page)
	}
	return pages
}

// rekeyed has the tabs of a page open it again under its new key, and its
// files sealed again. It runs under locks of every kind.
func (s *Server) rekeyed(string) {
	time.AfterFunc(0, func() {
		s.hub.Lock()
		defer s.hub.Unlock()
		s.refreshPeers(context.Background(), "", "")
	})
	s.nudgeRekey()
}
