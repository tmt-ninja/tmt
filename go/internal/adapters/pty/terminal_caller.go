//go:build darwin || linux

package pty

import (
	"context"
	"slices"
	"sync"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// CallerTerminalOwner is the member whose extra terminal processID runs in: the
// terminal's own supervisor names the owner and is an ancestor of the process.
// It is empty elsewhere, also when no supervisor answered in time.
func CallerTerminalOwner(ctx context.Context, root home.Root, processID int) core.IdentityID {
	chain, err := (runtime.Observer{Process: process.Runner{}}).CallerAncestry(ctx, processID)
	if err != nil {
		return ""
	}
	var found sync.Mutex
	var owner core.IdentityID
	nearest := len(chain)
	scanAuxiliaries(ctx, root, func(_ AuxiliaryTerminal, id core.IdentityID, client *TerminalConnection) {
		depth := slices.Index(chain, int(client.peerPID))
		found.Lock()
		defer found.Unlock()
		if depth >= 0 && depth < nearest {
			owner, nearest = id, depth
		}
	})
	return owner
}
