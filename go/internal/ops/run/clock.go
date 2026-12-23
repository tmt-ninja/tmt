package run

import (
	"os"
	"os/signal"
	"sync/atomic"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ops"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const beat = time.Second

// worker runs one clock serve on its own goroutine (ClockWorker),
// independent of any board refresh, tab or repaint.
type worker struct {
	cancelled atomic.Bool
	stop      chan struct{}
	finished  chan struct{}
	document  *ops.Object
	err       *ops.SquadError
}

func startWorker(core *ops.Core, config *ops.Config, foreground, continuous bool, now func() int64,
	spawn func(*ops.Core, bool) (ops.ClockFeed, *ops.SquadError), ready, allowed func() bool) *worker {
	w := &worker{stop: make(chan struct{}), finished: make(chan struct{})}
	reader := core.Cancellable(w.cancelled.Load)
	go func() {
		defer close(w.finished)
		document, err := ops.ServeClock(reader, config, ops.ClockLoop{
			Foreground: foreground, Continuous: continuous, Cancelled: w.cancelled.Load, Now: now, Spawn: spawn, Zone: time.Local, Ready: ready, Allowed: allowed,
			Wait: func() bool {
				select {
				case <-w.stop:
					return false
				case <-time.After(beat):
					return true
				}
			},
		})
		if err != nil && err.Cancelled && w.cancelled.Load() {
			document, err = ops.Obj("action", "run", "warnings", []any{}, "complete", true), nil
		}
		w.document, w.err = document, err
	}()
	return w
}

// halt cancels the serve, wakes an idle wait and joins it.
func (w *worker) halt() (*ops.Object, *ops.SquadError) {
	if !w.cancelled.Swap(true) {
		close(w.stop)
	}
	<-w.finished
	return w.document, w.err
}

func wallClock() int64 { return time.Now().UnixMilli() }

// boardClockNow is the board clock worker's time; tests speed it up.
var boardClockNow = wallClock

// startBoardClock is the clock an open board runs in manual mode and with a
// Core that has no background clock
// (board/mod.rs ClockWorker::spawn(core, config, false)): it competes for
// Core's clock slot and runs the idle-alert duty each beat, independent of
// refresh, tab or repaint. Without it idle alerts and cron hooks ran only
// while someone kept `cron run` open. The gate holds that work back until
// the board is fresh and its keys are quiet.
func startBoardClock(core *ops.Core, config *ops.Config, gate *clockGate) *worker {
	spawn := func(core *ops.Core, continuous bool) (ops.ClockFeed, *ops.SquadError) {
		started := time.Now()
		feed, err := spawnFeed(core, continuous)
		gate.spawned.Store(started.UnixNano())
		return feed, err
	}
	return startWorker(core, config, false, true, boardClockNow, spawn, gate.ready, gate.allowed.Load)
}

// inputQuiet is how long after a key the board clock keeps waiting: Core's
// first pass captures every host pane, which must not compete with typing.
const inputQuiet = 2 * time.Second

// clockGate opens the board clock once the board drew a fresh frame and no
// key arrived for inputQuiet. The input loop writes it; the clock reads it.
type clockGate struct {
	fresh   atomic.Bool
	allowed atomic.Bool  // the last read lets a board run the clock
	input   atomic.Int64 // wall-clock UnixNano of the last key
	spawned atomic.Int64 // UnixNano of the last Core clock child start, until traced
}

// takeSpawned returns a Core clock child start not yet traced.
func (g *clockGate) takeSpawned() (time.Time, bool) {
	at := g.spawned.Swap(0)
	return time.Unix(0, at), at != 0
}

func (g *clockGate) drawn(fresh, allowed bool) {
	if fresh {
		g.fresh.Store(true)
	}
	g.allowed.Store(allowed)
}

func (g *clockGate) typed(at time.Time) { g.input.Store(at.UnixNano()) }

func (g *clockGate) ready() bool {
	return g.fresh.Load() && time.Since(time.Unix(0, g.input.Load())) >= inputQuiet
}

// Clock is `cron run` and `cron tick` in the foreground: SIGINT, SIGTERM or
// SIGHUP stop it after joined cleanup.
func Clock(core *ops.Core, config *ops.Config, continuous bool) (*ops.Object, *ops.SquadError) {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, sys.StopSignals()...)
	defer signal.Stop(signals)
	w := startWorker(core, config, true, continuous, wallClock, spawnFeed, nil, nil)
	select {
	case <-signals:
	case <-w.finished:
	}
	return w.halt()
}
