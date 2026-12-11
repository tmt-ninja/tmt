//go:build darwin || linux

package process

import (
	"errors"
	"os"
	"os/signal"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Native InteractiveChild::with_deferred_suspend finishes the close before
// honoring a pending stop. Observe delivery through a second subscription,
// then check replay through a stand-in so the test process never suspends.
func TestLaunchCloseReplaysDeferredSuspend(t *testing.T) {
	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	defer self.Release()
	closeErr := errors.New("fixture close error")
	suspendErr := errors.New("fixture suspend error")
	var finished bool
	closed, restored := closeBeforeSuspend(func() error {
		observed := make(chan os.Signal, 1)
		signal.Notify(observed, sys.SuspendSignal)
		defer signal.Stop(observed)
		if err := self.Signal(sys.SuspendSignal); err != nil {
			t.Fatal(err)
		}
		select {
		case <-observed:
		case <-time.After(3 * time.Second):
			t.Fatal("test suspend was not delivered")
		}
		finished = true
		return closeErr
	}, func() error {
		if !finished {
			t.Error("stop replayed before launch storage finished closing")
		}
		return suspendErr
	})
	if closed != closeErr || restored != suspendErr {
		t.Fatalf("close = %v, suspend = %v, want separate errors", closed, restored)
	}
}
