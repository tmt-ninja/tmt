package storage

import (
	"context"
	"math/rand/v2"
	"time"
)

type patienceKey struct{}

// WithPatience lets an open, or the beginning of a transaction, try again until
// then while another command holds the store. One try waits for busyTimeout. A
// zero time ends the patience of the context it is given.
func WithPatience(ctx context.Context, until time.Time) context.Context {
	return context.WithValue(ctx, patienceKey{}, until)
}

func patiently(ctx context.Context, try func() error) error {
	until, _ := ctx.Value(patienceKey{}).(time.Time)
	for {
		err := try()
		if err == nil || !IsBusy(err) || ctx.Err() != nil || !time.Now().Before(until) {
			return err
		}
		// Commands that waited together do not ask again together.
		select {
		case <-ctx.Done():
			return err
		case <-time.After(rand.N(100 * time.Millisecond)):
		}
	}
}
