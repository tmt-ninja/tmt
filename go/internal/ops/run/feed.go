package run

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ops"
)

const (
	frameBytes = 1024 * 1024
	readWait   = 90 * time.Second
	cleanup    = 15 * time.Second
)

// feed is one Core clock child (cron_clock/core_clock.rs): bounded frame
// reads on its own goroutine and joined graceful shutdown. Only the latest
// report is buffered; durable run evidence stays in Core.
type feed struct {
	mu      sync.Mutex
	latest  *ops.Object
	ended   bool
	endErr  *ops.SquadError
	stopped atomic.Bool
	done    chan struct{}
}

func confirmFailed(err error) *ops.SquadError {
	return ops.ClockFailed("Core clock could not be confirmed: " + err.Error())
}

func cleanupFailed(err error) *ops.SquadError {
	return ops.ClockCleanupUnconfirmed("Core clock cleanup could not be confirmed: " + err.Error())
}

func spawnFeed(core *ops.Core, continuous bool) (ops.ClockFeed, *ops.SquadError) {
	f := &feed{done: make(chan struct{})}
	program := core.Executable()
	go func() {
		defer close(f.done)
		err := f.serve(program, continuous)
		f.mu.Lock()
		f.ended, f.endErr = true, err
		f.mu.Unlock()
	}()
	return f, nil
}

func (f *feed) serve(program string, continuous bool) *ops.SquadError {
	stop := f.stopped.Load
	args := []string{"tick", "--json"}
	if continuous {
		args = []string{"tick", "run", "--json"}
	}
	channel, startErr := invoke.StartLineChannel(invoke.LineChannelOptions{
		Program: program, Args: args, Deadline: time.Now().Add(cleanup), MaxFrameBytes: frameBytes,
	}, stop)
	if startErr != nil {
		return confirmFailed(startErr)
	}
	complete, reportedStop := true, false
	work := func() *ops.SquadError {
		for {
			bytes, err := channel.Receive(time.Now().Add(readWait), stop)
			if err != nil {
				if stop() {
					return nil
				}
				return confirmFailed(err)
			}
			value, decodeErr := ops.Decode(bytes)
			if decodeErr != nil {
				return confirmFailed(decodeErr)
			}
			report, err2 := ops.ClockProjection(value)
			if err2 != nil {
				return err2
			}
			complete = ops.Path(value, "complete") == true
			f.mu.Lock()
			f.latest = report
			f.mu.Unlock()
			reportedStop = ops.Path(value, "stopped") == true
			if !continuous || reportedStop {
				return nil
			}
		}
	}()
	// The supervisor owns isolated component groups: let it terminate and
	// reap them before forced cleanup is considered. A clock that reported
	// its own stop is exiting already: close and reap it, never signal it,
	// or its exit races the signal (#7796). Only cancellation, a failed read
	// or a continuous clock that is still running is terminated.
	var output *invoke.Output
	var closeErr *invoke.Error
	if work != nil || stop() || continuous && !reportedStop {
		output, closeErr = channel.Terminate(time.Now().Add(cleanup))
	} else {
		output, closeErr = channel.Close(time.Now().Add(cleanup), func() bool { return false })
	}
	if closeErr != nil {
		return cleanupFailed(closeErr)
	}
	if work != nil {
		return work
	}
	status := output.Status
	if !stop() && !status.Success() && (complete || status.Code != 1 || status.Signaled) {
		return ops.ClockFailed("Core clock could not be confirmed: unexpected exit after report")
	}
	return nil
}

func (f *feed) Take() (*ops.Object, bool, *ops.SquadError) {
	f.mu.Lock()
	defer f.mu.Unlock()
	report, ended, err := f.latest, f.ended, f.endErr
	f.latest, f.ended, f.endErr = nil, false, nil
	return report, ended, err
}

func (f *feed) Stop() *ops.SquadError {
	f.stopped.Store(true)
	<-f.done
	f.mu.Lock()
	defer f.mu.Unlock()
	err := f.endErr
	f.endErr = nil
	return err
}
