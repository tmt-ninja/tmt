//go:build darwin || linux

package process

import "github.com/tmt-ninja/tmt/go/internal/sys"

// SuspendBetweenWrites lets a Ctrl-Z stop this process only between two writes
// to a store. Stopped in a write, it would keep the store locked for every other
// command until the person types fg.
func SuspendBetweenWrites() {
	next := sys.CatchSuspend()
	if next == nil {
		return
	}
	go func() {
		for next() {
			sys.SuspendWhenFree()
		}
	}()
}
