package cli

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// driftEligible is native skill_reminder.rs eligible_for_drift (:49-87),
// after main.rs's early returns (providers show, workspace snapshots,
// discover, guarded add), which never reach the postamble: a
// human command other than machine channels, help and completion, launch,
// installation plumbing, hooks, upgrade workers, and the identity and
// binding commands, whose own outcome hint takes that one line.
func driftEligible(inv invocation) bool {
	if inv.json || len(inv.path) == 0 || strings.HasPrefix(inv.path[0], "__native-") {
		return false
	}
	switch inv.path[0] {
	case "api", "mcp", "help", "version", "completion", "__completion-script", "__complete", "init", "run",
		"learn", "install", "setup", "__flush", "__member-operation", takeOverCommand, "__clock", "__headless", "__hook", "__digest-hook", "upgrade", "identity", "name",
		"marked", "whoami", "unbind", "rm", "mv", "ls":
		return false
	case "providers", "discover":
		// Native main.rs:127-138 returns before every optional postamble.
		return false
	case "add":
		// add --expect is GuardedBind (parser.rs:584), which main.rs:139-142
		// also returns early; plain add is Bind, excluded above as identity.
		return false
	case "workspace":
		// workspace_snapshot_command.rs:18-27 eligible: main.rs:132-135.
		if len(inv.path) > 1 {
			switch inv.path[1] {
			case "show", "restore", "save", "ls", "rm":
				return false
			}
		}
	}
	return true
}

// presentSkillDrift is native skill_reminder::present with Outcome::None: only
// when stdin and stderr are terminals, a read-only drift inspection names
// the first location and the count. Every failure is silent.
func (app application) presentSkillDrift(root home.Root, userHome string, stderr io.Writer) {
	file, _ := stderr.(*os.File)
	if clistyle.DetectInteraction(false, app.stdin, nil, file).Prompt() != clistyle.Interactive {
		return
	}
	cwd, err := os.Getwd()
	if err != nil {
		return
	}
	drift, err := install.InspectLocalDrift(root, userHome, cwd, invoke.Getenv)
	if err != nil || len(drift) == 0 {
		return
	}
	_ = clistyle.WriteWarning(stderr, outputTerminal(stderr),
		fmt.Sprintf("Skill guidance needs inspection at %s (%d location(s)).", drift[0], len(drift)),
		"run "+flavor.Binary+" install for the intended provider; inspect conflicts before using --force, then reload the agent")
}
