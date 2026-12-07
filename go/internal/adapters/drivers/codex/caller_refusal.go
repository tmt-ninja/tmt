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

// StorageRefusal is native codex.rs storage_refusal through sandbox_refusal
// (:320-330): a Codex whose sandbox is set (CODEX_SANDBOX present) blocks
// writes to TMT storage.
func StorageRefusal(lookup func(string) (string, bool)) (output.RuntimeRefusal, bool) {
	if _, sandboxed := lookup("CODEX_SANDBOX"); !sandboxed {
		return output.RuntimeRefusal{}, false
	}
	return runtimeRefusal("codex-sandbox",
		"This Codex runs commands in its sandbox, which blocks writes to TMT storage.", ""), true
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
