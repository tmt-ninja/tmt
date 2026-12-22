package lockwait

import (
	"testing"
	"time"
)

type attempts struct {
	count, freeAt int
}

func (a *attempts) TryLock() bool {
	a.count++
	return a.count == a.freeAt
}

func TestUntilSleepsBetweenAttemptsAtAHeldLock(t *testing.T) {
	const wait = 50 * time.Millisecond
	held := &attempts{}
	if Until(held, time.Now().Add(wait)) {
		t.Fatal("took a held lock")
	}
	// One attempt per pause, and one more for the last, partial pause.
	if limit := int(wait/pause) + 1; held.count < 1 || held.count > limit {
		t.Fatalf("attempts = %d, want 1..%d", held.count, limit)
	}
}

func TestUntilTakesAFreeOrReleasedLock(t *testing.T) {
	for _, freeAt := range []int{1, 3} {
		lock := &attempts{freeAt: freeAt}
		if !Until(lock, time.Now().Add(time.Minute)) || lock.count != freeAt {
			t.Fatalf("freeAt %d: attempts = %d", freeAt, lock.count)
		}
	}
	if Until(&attempts{freeAt: 1}, time.Now()) {
		t.Fatal("took a lock after the deadline")
	}
}
