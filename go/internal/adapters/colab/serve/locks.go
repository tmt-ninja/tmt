package serve

import "sync"

// The serve's three locks are always taken in this order:
//
//  1. a page's edit lock: one edit of a page is prepared at a time;
//  2. the write lock: what the owner signs, for all pages;
//  3. the broadcast lock: commits and what the open tabs are sent.
//
// An edit that concerns one page reads and decodes under its page's lock only,
// so it delays no other page. Work on several pages holds the write lock
// throughout and takes no page lock.
type lockRank int

const (
	pageRank lockRank = iota + 1
	writeRank
	broadcastRank
)

// lockOrder observes every lock taken and released. Only tests set it, to fail
// on one taken out of order.
var lockOrder struct{ take, release func(lockRank) }

func (r lockRank) take() {
	if lockOrder.take != nil {
		lockOrder.take(r)
	}
}

func (r lockRank) release() {
	if lockOrder.release != nil {
		lockOrder.release(r)
	}
}

type writeLock struct{ mu sync.Mutex }

func (l *writeLock) Lock()   { writeRank.take(); l.mu.Lock() }
func (l *writeLock) Unlock() { l.mu.Unlock(); writeRank.release() }
func (l *writeLock) TryLock() bool {
	taken := l.mu.TryLock()
	if taken {
		writeRank.take()
	}
	return taken
}

type broadcastLock struct{ mu sync.Mutex }

func (l *broadcastLock) Lock()   { broadcastRank.take(); l.mu.Lock() }
func (l *broadcastLock) Unlock() { l.mu.Unlock(); broadcastRank.release() }
func (l *broadcastLock) TryLock() bool {
	taken := l.mu.TryLock()
	if taken {
		broadcastRank.take()
	}
	return taken
}

// pageLocks holds a lock only for pages with an edit running or waiting, so it
// has at most one entry for each admitted edit.
type pageLocks struct {
	mu    sync.Mutex
	pages map[string]*pageLock
}

type pageLock struct {
	mu    sync.Mutex
	users int
}

// lock waits for the page's running edit and returns the release.
func (l *pageLocks) lock(page string) func() {
	pageRank.take()
	l.mu.Lock()
	if l.pages == nil {
		l.pages = map[string]*pageLock{}
	}
	one := l.pages[page]
	if one == nil {
		one = &pageLock{}
		l.pages[page] = one
	}
	one.users++
	l.mu.Unlock()
	one.mu.Lock()
	return func() {
		one.mu.Unlock()
		l.mu.Lock()
		if one.users--; one.users == 0 {
			delete(l.pages, page)
		}
		l.mu.Unlock()
		pageRank.release()
	}
}
