package cli

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
)

// ownedBySupervisor is the pair rule production uses (adapters/pty
// verifyPanePair, native host/pty.rs verify_pair): the child's pinned chain
// must be built and its second link must be the supervisor. Any error, and a
// chain shorter than two links, is not owned: a caller that signals a
// process on this answer never does so on doubt.
func ownedBySupervisor(ctx context.Context, observer runtime.Observer, child, supervisor int) (bool, error) {
	chain, err := observer.PinnedCallerAncestry(ctx, child)
	if err != nil {
		return false, err
	}
	return len(chain) >= 2 && chain[1].PID == supervisor, nil
}
