package run

import (
	"sync"
	"sync/atomic"

	"github.com/tmt-ninja/tmt/go/internal/ops"
)

// Lane is the board's action lane (board/lane.rs): one goroutine runs the
// submitted jobs in order; each finished job's event waits on Events for
// the loop. Close cancels the job in flight and joins the goroutine.
type Lane struct {
	cancelled atomic.Bool
	jobs      chan ops.LaneJob
	events    chan ops.BoardEvent
	done      chan struct{}
	wake      chan struct{}
	mu        sync.Mutex
	queue     []ops.LaneJob
	closed    bool
}

// StartLane starts the lane's goroutine.
func StartLane(core *ops.Core) *Lane { return startLane(core, nil) }

// StartReadLane starts the reads lane: a read that hears what it heard on
// its previous run comes back marked unchanged, so it paints no frame.
func StartReadLane(core *ops.Core) *Lane { return startLane(core, ops.NewReadMemo()) }

func startLane(core *ops.Core, memo *ops.ReadMemo) *Lane {
	l := &Lane{jobs: make(chan ops.LaneJob), events: make(chan ops.BoardEvent, 1), done: make(chan struct{}),
		wake: make(chan struct{}, 1)}
	reader := core.Cancellable(l.cancelled.Load)
	go func() {
		defer close(l.done)
		for job := range l.jobs {
			event := job.RunRemembered(reader, memo, func(update ops.BoardEvent) {
				if !l.cancelled.Load() {
					l.events <- update
				}
			})
			if l.cancelled.Load() {
				continue
			}
			l.events <- event
		}
	}()
	go l.feed()
	return l
}

// feed hands queued jobs to the worker in order, so Submit never blocks the loop.
func (l *Lane) feed() {
	for {
		l.mu.Lock()
		if len(l.queue) == 0 {
			closed := l.closed
			l.mu.Unlock()
			if closed {
				close(l.jobs)
				return
			}
			<-l.wake
			continue
		}
		job := l.queue[0]
		l.queue = l.queue[1:]
		l.mu.Unlock()
		l.jobs <- job
	}
}

// Submit queues jobs in order.
func (l *Lane) Submit(jobs ...ops.LaneJob) {
	if len(jobs) == 0 {
		return
	}
	l.mu.Lock()
	l.queue = append(l.queue, jobs...)
	l.mu.Unlock()
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

// Events delivers each finished job's event, in submission order.
func (l *Lane) Events() <-chan ops.BoardEvent { return l.events }

// Close drops queued jobs, cancels the one in flight and joins the lane.
func (l *Lane) Close() {
	l.cancelled.Store(true)
	l.mu.Lock()
	l.queue, l.closed = nil, true
	l.mu.Unlock()
	select {
	case l.wake <- struct{}{}:
	default:
	}
	for {
		select {
		case <-l.events:
		case <-l.done:
			return
		}
	}
}
