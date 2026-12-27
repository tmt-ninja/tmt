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

// NotifyEnd cancels when the program is told to end or its terminal closes,
// and not on Ctrl-C.
func NotifyEnd(ctx context.Context) (context.Context, context.CancelFunc) {
	return signal.NotifyContext(ctx, sys.TerminationSignal, sys.HangupSignal)
}
