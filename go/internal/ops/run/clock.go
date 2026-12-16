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
	spawn func(*ops.Core, bool) (ops.ClockFeed, *ops.SquadError)) *worker {
	w := &worker{stop: make(chan struct{}), finished: make(chan struct{})}
	reader := core.Cancellable(w.cancelled.Load)
	go func() {
		defer close(w.finished)
		document, err := ops.ServeClock(reader, config, ops.ClockLoop{
			Foreground: foreground, Continuous: continuous, Cancelled: w.cancelled.Load, Now: now, Spawn: spawn, Zone: time.Local,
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

// startBoardClock is the clock every open board runs in the background
// (board/mod.rs ClockWorker::spawn(core, config, false)): it competes for
// Core's clock slot and runs the idle-alert duty each beat, independent of
// refresh, tab or repaint. Without it idle alerts and cron hooks ran only
// while someone kept `cron run` open.
func startBoardClock(core *ops.Core, config *ops.Config) *worker {
	return startWorker(core, config, false, true, boardClockNow, spawnFeed)
}

// Clock is `cron run` and `cron tick` in the foreground: SIGINT, SIGTERM or
// SIGHUP stop it after joined cleanup.
func Clock(core *ops.Core, config *ops.Config, continuous bool) (*ops.Object, *ops.SquadError) {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, sys.StopSignals()...)
	defer signal.Stop(signals)
	w := startWorker(core, config, true, continuous, wallClock, spawnFeed)
	select {
	case <-signals:
	case <-w.finished:
	}
	return w.halt()
}
