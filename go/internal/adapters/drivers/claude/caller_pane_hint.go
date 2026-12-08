package claude

// missingCallerPaneHint is native drivers/claude.rs
// ClaudeLifecycle::missing_caller_pane_hint (:399-403).
const missingCallerPaneHint = "This command may run inside a Claude background session that cannot be tied to a pane. Stop it (`claude agents --json` lists its id and sessionId; then `claude stop <id>`) and resume it in that pane: `tmt run <name> claude --resume <sessionId>`."

// MissingCallerPaneHint is the explanation a command may print after it
// failed to prove its caller's pane: a Claude background session sets
// CLAUDE_JOB_DIR, and its presence alone selects the hint (native var_os:
// set and empty counts). It never selects a caller or changes a result.
func MissingCallerPaneHint(lookup func(string) (string, bool)) (string, bool) {
	if lookup == nil {
		return "", false
	}
	if _, present := lookup("CLAUDE_JOB_DIR"); !present {
		return "", false
	}
	return missingCallerPaneHint, true
}
