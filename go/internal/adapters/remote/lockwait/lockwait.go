// Package lockwait waits for a held lock until a deadline without spinning.
package lockwait

import "time"

// pause is how long a waiter sleeps between attempts, and so about how long it
// takes to notice a released lock.
const pause = time.Millisecond

// Until takes lock unless deadline passes first. A free lock is taken at once.
func Until(lock interface{ TryLock() bool }, deadline time.Time) bool {
	for time.Now().Before(deadline) {
		if lock.TryLock() {
			return true
		}
		time.Sleep(min(pause, time.Until(deadline)))
	}
	return false
}
