//go:build darwin || linux

package process

import (
	"os"
	"os/signal"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// ContinueSuspendedChildren lets this process, for the rest of its life, pass
// fg on to the children that have left its process group.
//
// A new child is in its parent's group for a moment, with its signals held. A
// Ctrl-Z in that moment stops it once it has left the group and before its
// program runs. The shell's fg then continues only the parent, which waits for
// the child's start for good.
func ContinueSuspendedChildren() {
	continued := make(chan os.Signal, 1)
	signal.Notify(continued, sys.ContinueSignal)
	go func() {
		for range continued {
			sys.ContinueChildrenApart()
		}
	}()
}
