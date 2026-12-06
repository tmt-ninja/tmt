package claude

import (
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// CallerSessionMarker is native drivers/claude caller_session: Claude's
// documented CLAUDE_CODE_SESSION_ID and CLAUDE_PID. Native PID equality and
// ancestry, not these values, admit the root.
func CallerSessionMarker(lookup func(string) (string, bool)) core.CallerSessionMarker {
	session, hasSession := lookup("CLAUDE_CODE_SESSION_ID")
	pid, hasPID := lookup("CLAUDE_PID")
	return core.ClassifyCallerSession(hasSession || hasPID, callerSessionCoordinates(session, hasSession, pid, hasPID))
}

func callerSessionCoordinates(session string, hasSession bool, pid string, hasPID bool) *core.CallerSession {
	if !hasSession || !hasPID || !core.ValidUUID(session) || !core.ValidProviderSessionID(session) {
		return nil
	}
	runtime, ok := callerRuntimePID(pid)
	if !ok {
		return nil
	}
	return &core.CallerSession{Session: session, RuntimePID: &runtime}
}

// callerRuntimePID is native runtime_pid: a nonzero u32 written as text
// (Rust's integer parse admits one leading '+').
func callerRuntimePID(value string) (uint32, bool) {
	if strings.HasPrefix(value, "+") && !strings.HasPrefix(value, "++") {
		value = value[1:]
	}
	if value == "" || strings.HasPrefix(value, "-") || strings.HasPrefix(value, "+") {
		return 0, false
	}
	pid, err := strconv.ParseUint(value, 10, 32)
	return uint32(pid), err == nil && pid > 0
}
