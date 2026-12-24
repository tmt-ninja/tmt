package colabpage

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
	g.queue.Lock()
	all := g.waiting
	g.waiting = nil
	g.queue.Unlock()
	if g.done == nil {
		g.done = map[*T]bool{}
	}
	for _, other := range all {
		if other != v {
			g.done[other] = true
		}
	}
	work(all)
}

// Waiting counts callers queued for the next turn.
func (g *Together[T]) Waiting() int {
	g.queue.Lock()
	defer g.queue.Unlock()
	return len(g.waiting)
}
