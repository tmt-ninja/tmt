//go:build darwin || linux

package process

import (
	"os"
	"os/exec"
	"os/signal"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// ChildSignals is native InteractiveChild's ChildSignals (tmt-adapters
// process/interactive.rs): SIGTERM and SIGHUP sent to a foreground invocation
// are registered just before its spawn and reach only the direct child, while
// the invocation keeps waiting until that child is reaped, so the child's own
// status becomes the invocation's status. A signal that arrives before the
// spawn is held and forwarded once the child exists. Like native, the default
// disposition returns only when the invocation is done with the child.
type ChildSignals struct {
	signals chan os.Signal
	done    chan struct{}
	stopped chan struct{}
}

// HoldChildSignals registers TERM and HUP, and any extra signals (a test
// fixture's INT); call it just before the spawn and always Release it.
func HoldChildSignals(extra ...os.Signal) *ChildSignals {
	held := &ChildSignals{signals: make(chan os.Signal, 2+len(extra)), done: make(chan struct{})}
	signal.Notify(held.signals, append([]os.Signal{sys.TerminationSignal, sys.HangupSignal}, extra...)...)
	return held
}

// Forward relays held and later signals to child until Release. The process
// handle refuses a signal once Wait has reaped the child, so a reused PID is
// never signalled.
func (h *ChildSignals) Forward(child *os.Process) {
	h.stopped = make(chan struct{})
	go func() {
		defer close(h.stopped)
		for {
			select {
			case received := <-h.signals:
				_ = child.Signal(received)
			case <-h.done:
				return
			}
		}
	}()
}

// Release unregisters the signals and stops forwarding.
func (h *ChildSignals) Release() {
	signal.Stop(h.signals)
	close(h.done)
	if h.stopped != nil {
		<-h.stopped
	}
}

// StartAgent starts a launcher's agent. In a built-in terminal the launcher is
// the only job control, so it gives the agent the foreground until release;
// elsewhere the person's shell has that part.
func StartAgent(child *exec.Cmd, terminal *os.File, builtin bool) (release func(), err error) {
	if !builtin || terminal == nil {
		return func() {}, child.Start()
	}
	return sys.StartInForeground(child, terminal)
}
