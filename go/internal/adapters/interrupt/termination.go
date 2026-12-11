//go:build darwin || linux

package interrupt

import (
	"context"
	"os"
	"os/signal"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// NotifyTermination cancels on parent cancellation, SIGINT or SIGTERM.
// Call stop when the subscription is no longer needed.
func NotifyTermination(ctx context.Context) (context.Context, context.CancelFunc) {
	return signal.NotifyContext(ctx, os.Interrupt, sys.TerminationSignal)
}
