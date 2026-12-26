//go:build darwin || linux

package runtime

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// agentPrograms are the names under which the providers' agents run.
var agentPrograms = []string{"claude", "codex", "agy", "pi", "pi-rpc", "cursor-agent"}

// scriptAgents are the packages of agents that an interpreter runs, and
// interpreters the programs that may.
var (
	scriptAgents = []string{"claude-code", "codex", "pi-coding-agent"}
	interpreters = []string{"node", "nodejs", "bun", "deno", "python", "python3"}
	// interpreterVerbs stand before a script, as in "bun run".
	interpreterVerbs = []string{"run", "x", "exec"}
)

// BelowAgent reports whether an agent is among the processes above pid. It is
// how Core keeps one agent from answering for the person: it stops an
// accident, not intent, and proves nobody. An error means that the look was
// impossible, which a caller treats as an agent. A process of another user has
// no name here and is no agent of this one: a login shell is below such a one.
func (o Observer) BelowAgent(ctx context.Context, pid int) (bool, error) {
	table, err := o.ReadCallerProcessTable(ctx)
	if err != nil {
		return false, err
	}
	chain, err := table.chain(pid, true, 0)
	if err != nil {
		return false, err
	}
	var unread error // One that could be an agent; another may surely be one.
	for i, above := range chain {
		row := table.rows[above]
		if slices.Contains(agentPrograms, row.command) {
			return true, nil
		}
		if i == 0 || row.command != flavor.Binary && !slices.Contains(interpreters, row.command) {
			continue
		}
		argv, err := o.processArgv(ctx, above)
		if err != nil {
			unread = err
			continue
		}
		if runnerCommand(row.rawCommand, strings.Join(argv, " ")) || row.command != flavor.Binary && runsAgent(argv) {
			return true, nil
		}
	}
	if unread != nil {
		return false, unread
	}
	// A script agent, such as Pi's, is known by its arguments only.
	_, found, err := o.IdentifyCaller(ctx, pid, CallerMarkers{})
	return found, err
}

// runsAgent reads which script an interpreter runs. A word behind an option can
// be that option's value or the script, and nothing here knows every option of
// every interpreter, so both that word and the next one count.
func runsAgent(argv []string) bool {
	value := false
	for _, word := range argv[min(1, len(argv)):] {
		switch {
		case word == "--":
			value = false
		case strings.HasPrefix(word, "-"):
			value = !strings.Contains(word, "=")
		case agentScript(word):
			return true
		case !value && !slices.Contains(interpreterVerbs, word):
			return false
		default:
			value = false
		}
	}
	return false
}

func agentScript(script string) bool {
	name := filepath.Base(script)
	if slices.Contains(agentPrograms, strings.TrimSuffix(name, filepath.Ext(name))) {
		return true
	}
	_, packaged, found := strings.Cut(script, "/node_modules/")
	return found && slices.ContainsFunc(strings.Split(packaged, "/"), func(part string) bool { return slices.Contains(scriptAgents, part) })
}
