//go:build darwin || linux

package pty

import (
	"context"
	"errors"
	"os"
	"sync/atomic"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const memberJobTick = 200 * time.Millisecond

type memberChild struct {
	pid     int
	exited  chan struct{}
	signals chan memberSignal
	stopped atomic.Bool
	exit    ptyprotocol.Exit // read only after exited closes
	waitErr error
	// started is when the program began, or when its launch reported that the
	// agent runs. Only the service writes it after the start.
	started time.Time
	// headless is a program that TMT drives over pipes. Its terminal only
	// shows; nothing that arrives there is written to it.
	headless bool
}

type memberSignal struct {
	request sys.PTYSignal
	reply   chan error
	// reapOnly asks only for a reap: no signal is sent, and an exited
	// child closes exited without a reply.
	reapOnly bool
}

// reaped reports whether the child has been reaped: its pid is gone.
func (c *memberChild) reaped() bool {
	select {
	case <-c.exited:
		return true
	default:
		return false
	}
}

func (c *memberChild) watch(master *os.File, child *os.Process) {
	defer close(c.exited)
	tick := time.NewTicker(memberJobTick)
	defer tick.Stop()
	for {
		if c.poll(child) {
			return
		}
		select {
		case <-tick.C:
		case signal := <-c.signals:
			// Reaping and signaling share this owner; never signal a
			// numeric group after its launcher has been reaped.
			if c.poll(child) {
				if !signal.reapOnly {
					signal.reply <- c.waitErr
				}
				return
			}
			if signal.reapOnly {
				signal.reply <- nil
				continue
			}
			signal.reply <- sys.SignalPTYChildGroups(master, c.pid, signal.request)
		}
	}
}

func (c *memberChild) poll(child *os.Process) bool {
	for {
		status, err := sys.PollPTYChild(child)
		if err != nil {
			_ = child.Release()
			c.waitErr = errors.Join(process.ErrChildCleanupUnconfirmed, err)
			return true
		}
		switch status.Kind {
		case sys.PTYStopped:
			c.stopped.Store(true)
		case sys.PTYContinued:
			c.stopped.Store(false)
		case sys.PTYExited, sys.PTYSignaled:
			if status.Kind == sys.PTYSignaled {
				c.exit.Kind = ptyprotocol.ExitSignal
			}
			c.exit.Value = int32(status.Value)
			c.stopped.Store(false)
			return true
		default:
			return false
		}
	}
}

// reapNow is native supervisor run's reap on every wake (:525): before the
// service answers a client, an exited child is reaped and reported, so a pid
// the caller already observes gone is never answered as running.
func (c *memberChild) reapNow(ctx context.Context) bool {
	reply := make(chan error, 1)
	select {
	case <-c.exited:
		return true
	case <-ctx.Done():
		return false
	case c.signals <- memberSignal{reply: reply, reapOnly: true}:
	}
	select {
	case <-c.exited:
		return true
	case <-ctx.Done():
	case <-reply:
	}
	return false
}

func (c *memberChild) signal(ctx context.Context, request sys.PTYSignal) error {
	reply := make(chan error, 1)
	select {
	case <-c.exited:
		return c.waitErr
	case <-ctx.Done():
		return ctx.Err()
	case c.signals <- memberSignal{request: request, reply: reply}:
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-reply:
		return err
	}
}
