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
