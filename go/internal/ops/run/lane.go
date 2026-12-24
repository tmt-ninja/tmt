package run

import (
	"slices"
	"sync"
	"sync/atomic"

	"github.com/tmt-ninja/tmt/go/internal/ops"
)

// Lane is the board's action lane (board/lane.rs): one goroutine runs the
// submitted jobs in order; each finished job's event waits on Events for
// the loop. Close cancels the job in flight and joins the goroutine.
//
// A job with a slot is latest-wins: a newer job of the same slot replaces a
// queued one, and stops a running one at its next Core request; a
// superseded job's result never reaches Events (#7784).
//
// A job aside waits for long, as a member's stop does: it runs in a goroutine of
// its own, so the jobs after it do not wait for it.
type Lane struct {
	cancelled atomic.Bool
	events    chan ops.BoardEvent
	done      chan struct{}
	wake      chan struct{}
	mu        sync.Mutex
	queue     []ops.LaneJob
	running   laneRun // the job handed to the worker, until it finishes
	closed    bool
	// aside counts the jobs aside, until their events are taken.
	aside        sync.WaitGroup
	asideRunning atomic.Int32
	reader       *ops.Core
}

// laneRun is one job on its way through the worker.
type laneRun struct {
	job  ops.LaneJob
	gone *atomic.Bool // a newer job of its slot arrived
}

// StartLane starts the lane's goroutine.
func StartLane(core *ops.Core) *Lane { return startLane(core, nil) }

// StartReadLane starts the reads lane: a read that hears what it heard on
// its previous run comes back marked unchanged, so it paints no frame.
func StartReadLane(core *ops.Core) *Lane { return startLane(core, ops.NewReadMemo()) }

func startLane(core *ops.Core, memo *ops.ReadMemo) *Lane {
	l := &Lane{events: make(chan ops.BoardEvent, 1), done: make(chan struct{}), wake: make(chan struct{}, 1)}
	reader := core.Cancellable(l.cancelled.Load)
	l.reader = reader
	go func() {
		defer close(l.done)
		for {
			run, ok := l.next()
			if !ok {
				return
			}
			dropped := func() bool { return l.cancelled.Load() || run.gone.Load() }
			event := run.job.RunRemembered(reader.Between(run.gone.Load), memo, func(update ops.BoardEvent) {
				if !dropped() {
					l.events <- update
				}
			})
			l.mu.Lock()
			l.running = laneRun{}
			l.mu.Unlock()
			if dropped() {
				continue
			}
			l.events <- event
		}
	}()
	return l
}

// next waits for the next queued job and marks it running; false once the
// lane is closed and drained. Submit never blocks on the worker.
func (l *Lane) next() (laneRun, bool) {
	for {
		l.mu.Lock()
		if len(l.queue) > 0 {
			run := laneRun{job: l.queue[0], gone: new(atomic.Bool)}
			l.queue = l.queue[1:]
			l.running = run
			l.mu.Unlock()
			return run, true
		}
		closed := l.closed
		l.mu.Unlock()
		if closed {
			return laneRun{}, false
		}
		<-l.wake
	}
}

// Submit queues jobs in order; a slot's job supersedes that slot's earlier
// one, queued or running.
func (l *Lane) Submit(jobs ...ops.LaneJob) {
	if len(jobs) == 0 {
		return
	}
	l.mu.Lock()
	for _, job := range jobs {
		if job.Aside() {
			if !l.closed {
				l.runAside(job)
			}
			continue
		}
		if slot := job.Slot(); slot != "" {
			l.queue = slices.DeleteFunc(l.queue, func(queued ops.LaneJob) bool { return queued.Slot() == slot })
			if l.running.gone != nil && l.running.job.Slot() == slot {
				l.running.gone.Store(true)
			}
		}
		l.queue = append(l.queue, job)
	}
	l.mu.Unlock()
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

// runAside runs one job next to the worker. Submit holds the lock, so Close
// sees either no job or one that it waits for.
func (l *Lane) runAside(job ops.LaneJob) {
	l.aside.Add(1)
	l.asideRunning.Add(1)
	go func() {
		defer l.aside.Done()
		defer l.asideRunning.Add(-1)
		event := job.Run(l.reader)
		if !l.cancelled.Load() {
			l.events <- event
		}
	}()
}

// idle reports no queued job and none running.
func (l *Lane) idle() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.queue) == 0 && l.running.gone == nil && l.asideRunning.Load() == 0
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
	ended := make(chan struct{})
	go func() {
		<-l.done
		l.aside.Wait()
		close(ended)
	}()
	for {
		select {
		case <-l.events:
		case <-ended:
			return
		}
	}
}
