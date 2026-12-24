//go:build darwin || linux

package process

import (
	"os"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// SuspendBetweenWrites lets a Ctrl-Z stop this process only between two writes
// to a store. Stopped in a write, it would keep the store locked for every other
// command until the person types fg. Stopped while it starts a program, it would
// not give the terminal back to the shell on Linux.
func SuspendBetweenWrites() {
	requests := make(chan os.Signal, 1)
	if !sys.CatchSuspend(requests) {
		return
	}
	go func() {
		for range requests {
			ready := make(chan struct{})
			go func() {
				for {
					select {
					case <-ready:
						return
					case <-time.After(10 * time.Millisecond):
						sys.ContinueHeldStarts()
					}
				}
			}()
			sys.SuspendWhenFree(requests, func() { close(ready) })
		}
	}()
}
