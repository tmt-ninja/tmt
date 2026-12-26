//go:build darwin || linux

package runtime

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// HeadlessCommand is the first word of TMT's headless runner. The runner
// drives one provider process over pipes, for one member.
const HeadlessCommand = "__headless"

// isRunner reports that parent, the parent of a Codex app-server, is TMT's
// headless runner. Such an app-server has the runner as its only client, so it
// belongs to one member, and the runner is that member's agent process: the one
// that TMT starts, records, stops and waits for. Every other app-server may
// serve several members and stays shared. An unreadable parent is no runner.
func (o Observer) isRunner(ctx context.Context, parent int, command string) bool {
	if !validPID(parent) || filepath.Base(command) != flavor.Binary {
		return false
	}
	args, err := o.processText(ctx, parent, psArgs, 16*1024)
	return err == nil && runnerCommand(command, args)
}

// mainOrRunner is findMain for a member that may have no screen: there the
// runner is the main process, for the provider below it and for itself.
func (o Observer) mainOrRunner(ctx context.Context, rows map[int]processRow, caller, pane int, provider string) int {
	main := findMain(rows, caller, pane, provider)
	if main == 0 {
		row := rows[caller]
		if !o.isRunner(ctx, caller, row.rawCommand) {
			return 0
		}
		row.command = provider
		rows[caller] = row
		return findMain(rows, caller, pane, provider)
	}
	if main != pane {
		if runner := o.runnerAbove(ctx, parentsIn(rows, main)); runner != 0 {
			return runner
		}
	}
	return main
}

// runnerAbove finds the runner of an app-server, or 0. Codex from npm has its
// Node script in between. at(1) is the app-server's parent, at(2) the next.
func (o Observer) runnerAbove(ctx context.Context, at func(n int) (pid int, command string)) int {
	for n := 1; n <= 2; n++ {
		pid, command := at(n)
		if o.isRunner(ctx, pid, command) {
			return pid
		}
		if name := filepath.Base(command); name != "node" && name != "nodejs" {
			return 0
		}
	}
	return 0
}

func parentsIn(rows map[int]processRow, pid int) func(int) (int, string) {
	return func(n int) (int, string) {
		above := pid
		for range n {
			above = rows[above].parent
		}
		return above, rows[above].rawCommand
	}
}

func runnerCommand(command, args string) bool {
	if filepath.Base(command) != flavor.Binary {
		return false
	}
	tail, ok := commandTail(strings.TrimSpace(args), command, flavor.Binary, flavor.Binary)
	if !ok {
		return false
	}
	words := strings.Fields(tail)
	return len(words) > 0 && words[0] == HeadlessCommand
}
