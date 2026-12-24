//go:build darwin || linux

package process

import (
	"os"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// SuspendBetweenWrites lets a Ctrl-Z stop this process only between two writes
// to a store. Stopped in a write, it would keep the store locked for every other
// command until the person types fg.
func SuspendBetweenWrites() {
	requests := make(chan os.Signal, 1)
	if !sys.CatchSuspend(requests) {
		return
	}
	go func() {
		for range requests {
			sys.SuspendWhenFree(requests)
		}
	}()
}
