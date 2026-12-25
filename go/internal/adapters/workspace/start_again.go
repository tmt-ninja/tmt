package workspace

import (
	"context"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// failedStartEnded says that this member's last start failed and is over: its
// launch saw the agent end with an error, no other start is under way, and the
// recorded agent is gone. Anything that is not known is not a proof.
func failedStartEnded(ctx context.Context, remembered *core.ResumeSession, binding *core.Binding) bool {
	return remembered != nil && remembered.StaleAtMs != nil && remembered.PendingAtMs == nil && agentGone(ctx, binding)
}

// agentGone proves that the recorded agent does not live.
func agentGone(ctx context.Context, binding *core.Binding) bool {
	if binding == nil {
		return true
	}
	agent := binding.Session.Runtime
	if agent == nil {
		return binding.Session.RuntimeState == "ended"
	}
	if agent.PID > 1<<31-1 {
		return false
	}
	observed, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, int(agent.PID))
	return err == nil && observed.Match(runtime.Incarnation{PID: int(agent.PID), Start: agent.StartIdentity}) == runtime.Gone
}

// startFailedAgain prepares the members whose last start failed and is over, so
// that the same restore brings them back once the cause is gone.
func startFailedAgain(ctx context.Context, rows []preparedRevival, records []PreviewRecord, executable string) {
	for i := range rows {
		row := &rows[i]
		if !row.stale {
			continue
		}
		index := slices.IndexFunc(records, func(record PreviewRecord) bool { return string(record.Identity.ID) == row.saved.Identity.ID })
		if index >= 0 && failedStartEnded(ctx, records[index].Remembered, records[index].Binding) {
			row.prepareCommand(executable)
			if len(row.argv) != 0 {
				row.again = true
				if binding := records[index].Binding; binding != nil {
					row.agent = binding.Session.Runtime
				}
			}
		}
	}
}

// stillOver looks again right before a member whose start failed is started:
// another start may have begun, or taken the record, since the restore began.
func stillOver(ctx context.Context, root home.Root, id core.IdentityID, before *core.ProcessIncarnation) bool {
	records, err := readSettled(ctx, func(ctx context.Context) ([]storage.WorkspaceIdentity, error) {
		return storage.ReadWorkspacePreview(ctx, root, []core.IdentityID{id})
	})
	if err != nil || len(records) != 1 {
		return false
	}
	remembered, binding := records[0].Remembered, records[0].Binding
	if remembered == nil || remembered.PendingAtMs != nil || !agentGone(ctx, binding) {
		return false
	}
	var agent *core.ProcessIncarnation
	if binding != nil {
		agent = binding.Session.Runtime
	}
	if (agent == nil) != (before == nil) || agent != nil && *agent != *before {
		return false
	}
	launches, err := readSettled(ctx, func(ctx context.Context) (map[core.IdentityID]storage.LaunchBegun, error) {
		return storage.ReadLaunchesBegun(ctx, root, []core.IdentityID{id})
	})
	launch := launches[id]
	return err == nil && !(launch.Pending && launcherLives(runtime.Observer{Process: process.Runner{}}, launch.Owner))
}

// failedIn says that a restore opened this pane on this very server and saw the
// start in it end.
func failedIn(root home.Root, hostName string, server core.ProcessIncarnation, pane string) bool {
	for _, failed := range readOpened(root, hostName, server).Failed {
		if failed == pane {
			return true
		}
	}
	return false
}
