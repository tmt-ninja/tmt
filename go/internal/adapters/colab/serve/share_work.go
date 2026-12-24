package serve

import (
	"context"
	"sync"
)

// shareWork is the starts and stops of sharing that go on apart from the
// request that asked for them (sharingRequest).
type shareWork struct {
	sync.Mutex
	running sync.WaitGroup
	pages   map[string]*shareJob // one for each page
}

type shareJob struct {
	operation, payload string
	cancel             context.CancelFunc
	done               chan struct{} // closed when out and err are there
	out                object
	err                error
}

// end cuts off what runs and waits for it. No request may come any more.
func (w *shareWork) end() {
	w.Lock()
	for _, job := range w.pages {
		job.cancel()
	}
	w.Unlock()
	w.running.Wait()
}
