//go:build darwin || linux

package interrupt

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

func TestNotifyTerminationCancelsOnEachSignal(t *testing.T) {
	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	defer self.Release()
	for _, signal := range []os.Signal{os.Interrupt, sys.TerminationSignal} {
		t.Run(signal.String(), func(t *testing.T) {
			ctx, stop := NotifyTermination(t.Context())
			defer stop()
			if err := self.Signal(signal); err != nil {
				t.Fatal(err)
			}
			select {
			case <-ctx.Done():
				if ctx.Err() != context.Canceled {
					t.Fatalf("termination canceled with %v", ctx.Err())
				}
			case <-time.After(time.Second):
				t.Fatalf("no cancellation on %v", signal)
			}
		})
	}
}
