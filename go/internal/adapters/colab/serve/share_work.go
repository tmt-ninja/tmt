package serve

import "sync"

// shareWork is the starts and stops of sharing that go on apart from the
// request that asked for them (sharingRequest).
type shareWork struct {
	sync.Mutex
	running sync.WaitGroup
	pages   map[string]*shareJob // one for each page
}

type shareJob struct {
	operation, payload string
	done               chan struct{} // closed when out and err are there
	out                object
	err                error
}
