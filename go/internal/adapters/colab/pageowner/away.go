package pageowner

import (
	"errors"
	"sync"
)

// ErrShared refuses a change to a page whose text is on a share service now.
var ErrShared = errors.New("COLAB_SHARED")

// ErrTopic refuses a change to a page that holds what an archived topic had.
// Only bringing the topic back changes it (#9479).
var ErrTopic = errors.New("COLAB_TOPIC_ARCHIVED")

// Away holds the pages that are shared. Their text is changed only there.
type Away struct {
	mu    sync.Mutex
	pages map[string]bool
}

// Has reports whether a page is shared. A nil Away has none.
func (a *Away) Has(page string) bool {
	if a == nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.pages[page]
}

// Set marks a page as shared, or as back.
func (a *Away) Set(page string, away bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !away {
		delete(a.pages, page)
		return
	}
	if a.pages == nil {
		a.pages = map[string]bool{}
	}
	a.pages[page] = true
}

// Refuse has the open tabs' changes to those pages refused.
func (s *Set) Refuse(away *Away) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.away = away
	for _, p := range s.pages {
		p.mu.Lock()
		p.away = away
		p.mu.Unlock()
	}
}

// Settled waits for the changes that were on their way when a page went away.
func (s *Set) Settled(page string) {
	s.mu.Lock()
	p := s.pages[page]
	s.mu.Unlock()
	if p != nil {
		p.mu.Lock()
		defer p.mu.Unlock()
	}
}
