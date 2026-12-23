package tick

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/adapters/config"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

type clockWorkStore interface {
	ClockNeeded(context.Context) (bool, error)
}

// ReadServiceNeed reads the mode and whether any work waits for a clock:
// stored work first, then automatic workspace snapshots, which need the
// setting and at least one workspace that was recorded before. The snapshot
// interval does not matter here; it limits only the refresh by commands.
func ReadServiceNeed(ctx context.Context, root home.Root, store clockWorkStore) (ServiceNeed, error) {
	mode, err := config.ServiceMode(root)
	if err != nil {
		return ServiceNeed{}, err
	}
	need := ServiceNeed{Mode: mode}
	if need.Scheduled, err = store.ClockNeeded(ctx); err != nil || need.Scheduled {
		return need, err
	}
	snapshots, err := config.WorkspaceCaptureEnabled(root)
	if err != nil {
		return need, err
	}
	need.Scheduled = snapshots && len(workspace.RecordedSockets(root)) != 0
	return need, nil
}
