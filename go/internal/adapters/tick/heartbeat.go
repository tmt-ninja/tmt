package tick

import (
	"sync"
	"time"
)

// heartbeat keeps the lease alive, for the clock and for the lane of its jobs.
type heartbeat struct {
	mu    sync.Mutex
	time  clockTime
	lease clockLease
	last  clockReading
	lost  error
}

func (h *heartbeat) renew(at clockReading) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.beat(at)
}

func (h *heartbeat) beat(at clockReading) error {
	if h.lost == nil {
		if h.lost = h.lease.Renew(at.wallMs); h.lost == nil {
			h.last = at
		}
	}
	return h.lost
}

// keep renews when the last beat is ten seconds old. The elapsed time stands
// still while the computer sleeps, but others judge the lease by the wall clock.
func (h *heartbeat) keep() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	at := h.time.now()
	due := at.elapsed-h.last.elapsed >= heartbeatInterval || at.wallMs >= h.last.wallMs+uint64(heartbeatInterval/time.Millisecond)
	if h.lost != nil || !due {
		return h.lost
	}
	return h.beat(at)
}

// failed is why the lease was lost, or nil.
func (h *heartbeat) failed() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.lost
}

// await returns what the lane sends and keeps the lease alive until then. A
// lost lease calls lost, so that the lane ends early.
func await[T any](h *heartbeat, lane <-chan T, lost func()) T {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case result := <-lane:
			return result
		case <-ticker.C:
			if h.keep() != nil {
				lost()
			}
		}
	}
}
