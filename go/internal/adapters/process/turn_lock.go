//go:build darwin || linux

package process

import (
	"context"
	"os"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// WaitTurn holds the file at path for this process alone, waiting while
// another one does, until the answered release or this process's end.
func WaitTurn(ctx context.Context, path string, poll time.Duration) (release func(), err error) {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, err
	}
	for {
		held, err := sys.TryLockExclusive(file)
		if held && err == nil {
			return func() { _ = file.Close() }, nil
		}
		if err != nil {
			_ = file.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			_ = file.Close()
			return nil, ctx.Err()
		case <-time.After(poll):
		}
	}
}
