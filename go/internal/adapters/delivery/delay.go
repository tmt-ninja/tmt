package delivery

import (
	"context"
	"time"
)

// WaitBeforeSubmit observes cancellation between paste and submission.
func WaitBeforeSubmit(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
	return ctx.Err()
}
