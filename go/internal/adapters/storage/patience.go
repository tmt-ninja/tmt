package storage

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"
)

// ErrNotWanted ends the wait of a caller whose work is no longer wanted.
var ErrNotWanted = errors.New("storage wait called off")

type patience struct {
	until  time.Time
	wanted func() bool
}

type patienceKey struct{}

// WithPatience lets an open, or the beginning of a transaction, try again until
// then while another command holds the store. One try waits for busyTimeout, and
// all calls with this context share the one end. wanted is asked before each
// further try.
func WithPatience(ctx context.Context, until time.Time, wanted func() bool) context.Context {
	return context.WithValue(ctx, patienceKey{}, patience{until, wanted})
}

// WithoutPatience ends the patience of the context it is given.
func WithoutPatience(ctx context.Context) context.Context {
	return context.WithValue(ctx, patienceKey{}, patience{})
}

// StillWanted asks what WithPatience was given.
func StillWanted(ctx context.Context) bool {
	p, _ := ctx.Value(patienceKey{}).(patience)
	return p.wanted == nil || p.wanted()
}

func patiently(ctx context.Context, try func() error) error {
	p, _ := ctx.Value(patienceKey{}).(patience)
	for {
		err := try()
		if err == nil || !IsBusy(err) || ctx.Err() != nil || !time.Now().Before(p.until) {
			return err
		}
		// Commands that waited together do not ask again together.
		select {
		case <-ctx.Done():
			return err
		case <-time.After(rand.N(100 * time.Millisecond)):
		}
		if !StillWanted(ctx) {
			return ErrNotWanted
		}
	}
}
