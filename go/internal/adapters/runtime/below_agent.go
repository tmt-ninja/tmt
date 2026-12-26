//go:build darwin || linux

package runtime

import (
	"context"
	"slices"
)

// agentPrograms are the names under which the providers' agents run.
var agentPrograms = []string{"claude", "codex", "agy", "pi", "pi-rpc", "cursor-agent"}

// BelowAgent reports whether an agent is among the processes above pid. It is
// how Core keeps one agent from answering for the person: it stops an
// accident, not intent, and proves nobody. An error means that the look was
// impossible, which a caller treats as an agent.
func (o Observer) BelowAgent(ctx context.Context, pid int) (bool, error) {
	table, err := o.ReadCallerProcessTable(ctx)
	if err != nil {
		return false, err
	}
	chain, err := table.chain(pid, true, 0)
	if err != nil {
		return false, err
	}
	for i, above := range chain {
		row := table.rows[above]
		if slices.Contains(agentPrograms, row.command) || i > 0 && o.isRunner(ctx, above, row.rawCommand) {
			return true, nil
		}
	}
	// A script agent, such as Pi's, is known by its arguments only.
	_, found, err := o.IdentifyCaller(ctx, pid, CallerMarkers{})
	return found, err
}
