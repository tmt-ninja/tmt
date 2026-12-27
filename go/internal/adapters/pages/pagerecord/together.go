package pagerecord

import "sync"

// Together lets many callers share one piece of slow work, such as waiting
// for the disk. Whoever gets the next turn does it for all who wait.
type Together[T any] struct {
	queue, turn sync.Mutex
	waiting     []*T
	done        map[*T]bool
}

// Do returns after work has run with v among its items. Calls of work never
// overlap, and items keep the order they came in.
func (g *Together[T]) Do(v *T, work func([]*T)) {
	g.queue.Lock()
	g.waiting = append(g.waiting, v)
	g.queue.Unlock()
	g.turn.Lock()
	defer g.turn.Unlock()
	if g.done[v] {
		delete(g.done, v)
		return
	}
	all := g.Take()
	delete(g.done, v)
	work(all)
}

// Take gives work, while it runs, the callers that have come since it began.
// It has to serve them too.
func (g *Together[T]) Take() []*T {
	g.queue.Lock()
	all := g.waiting
	g.waiting = nil
	g.queue.Unlock()
	if g.done == nil {
		g.done = map[*T]bool{}
	}
	for _, v := range all {
		g.done[v] = true
	}
	return all
}

// Waiting counts the callers whose work has not begun.
func (g *Together[T]) Waiting() int {
	g.queue.Lock()
	defer g.queue.Unlock()
	return len(g.waiting)
}
