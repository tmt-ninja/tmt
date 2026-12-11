//go:build darwin || linux

package process

import (
	"os"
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

// HoldChildSignals registers TERM and HUP; call it just before the spawn and
// always Release it.
func HoldChildSignals() *ChildSignals {
	held := &ChildSignals{signals: make(chan os.Signal, 2), done: make(chan struct{})}
	signal.Notify(held.signals, sys.TerminationSignal, sys.HangupSignal)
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

// CloseBeforeSuspend finishes launch storage closure before honoring Ctrl-Z.
// Call after spawning the foreground child, which keeps terminal job control.
// The Go process receives signals on multiple threads, so a thread-local mask
// would not keep the launcher running during the close.
func CloseBeforeSuspend(closeStore func() error) (closed, restored error) {
	return closeBeforeSuspend(closeStore, func() error {
		self, err := os.FindProcess(os.Getpid())
		if err != nil {
			return err
		}
		defer self.Release()
		return self.Signal(sys.SuspendSignal)
	})
}

func closeBeforeSuspend(closeStore, suspend func() error) (closed, restored error) {
	stops := make(chan os.Signal, 1)
	signal.Notify(stops, sys.SuspendSignal)
	defer func() {
		// Stop waits for in-flight notifications and restores the prior
		// disposition. Replay only to this launcher, never to the child or
		// the terminal's process group.
		signal.Stop(stops)
		select {
		case <-stops:
			restored = suspend()
		default:
		}
	}()
	return closeStore(), nil
}
