package pi

import (
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// CallerRefusal is native drivers/pi.rs caller_refusal (:641-653): a Pi
// without a dedicated pane (pi-rpc or --mode rpc) cannot be attributed to
// one. quotedName is the shell-quoted name the fix should start, or "".
func CallerRefusal(quotedName string) output.RuntimeRefusal {
	if quotedName == "" {
		quotedName = "<name>"
	}
	fix := flavor.Binary + " run " + quotedName + " pi"
	return output.RuntimeRefusal{
		Reason:      "pi-shared-rpc",
		Why:         "This Pi process runs without a dedicated terminal pane (`pi-rpc` / `--mode rpc`), so TMT cannot tell which pane commands come from.",
		Consequence: "This agent can still receive messages, but it cannot name itself, send as itself, or reply; anyone waiting on it will time out.",
		Fix:         fix,
		Instruction: "Exit this Pi, then start it with:  " + fix,
	}
}
