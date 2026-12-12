package codex

import (
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// CallerRefusal is native drivers/codex.rs caller_refusal (:555-563) through
// runtime_refusal (:304-318): a Codex whose commands run through its shared
// app-server cannot be attributed to a pane. quotedName is the shell-quoted
// name the fix should start, or "" for <name>.
func CallerRefusal(quotedName string) output.RuntimeRefusal {
	return runtimeRefusal("codex-shared-server",
		"This Codex runs commands through Codex's shared background server, so TMT cannot tell which pane they come from.",
		quotedName)
}

// StorageRefusal never includes operands, message bodies or receipts.
// command is a parsed command path, or empty for shared storage operations.
func StorageRefusal(lookup func(string) (string, bool), root, command string, managed func() bool) (output.RuntimeRefusal, bool) {
	if _, sandboxed := lookup("CODEX_SANDBOX"); !sandboxed {
		return output.RuntimeRefusal{}, false
	}
	label := "this command"
	if command != "" {
		label = flavor.Binary + " " + command
	}
	if command == "reply" || command == "x ack" {
		fix := "Exit Codex and restart it with " + flavor.Binary + " run <name> codex."
		if managed != nil && managed() {
			fix = "You do not need it: TMT records your final message in this turn as your reply."
		}
		return output.RuntimeRefusal{
			Reason: "codex-sandbox",
			Why:    "This Codex sandbox does not let commands write TMT data, so " + label + " cannot save.",
			Fix:    fix, Instruction: fix,
		}, true
	}
	const fix = "Approve running it outside the sandbox when Codex asks; if your policy does not allow that, this command is not available in this Codex."
	return output.RuntimeRefusal{
		Reason: "codex-sandbox",
		Why:    "This Codex sandbox blocks writes to TMT data at " + root + ", so " + label + " did not run.",
		Fix:    fix, Instruction: fix,
	}, true
}

func runtimeRefusal(reason, why, quotedName string) output.RuntimeRefusal {
	if quotedName == "" {
		quotedName = "<name>"
	}
	fix := flavor.Binary + " run " + quotedName + " codex"
	return output.RuntimeRefusal{
		Reason:      reason,
		Why:         why,
		Consequence: "This agent can still receive messages, but it cannot name itself, send as itself, or reply; anyone waiting on it will time out.",
		Fix:         fix,
		Instruction: "Exit this Codex, then start it with:  " + fix,
	}
}
