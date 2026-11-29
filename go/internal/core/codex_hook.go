package core

// CodexHookKind identifies an admitted provider lifecycle or turn event.
type CodexHookKind string

const (
	CodexHookStarted           CodexHookKind = "started"
	CodexHookResumed           CodexHookKind = "resumed"
	CodexHookCleared           CodexHookKind = "cleared"
	CodexHookCompacted         CodexHookKind = "compacted"
	CodexHookForked            CodexHookKind = "forked"
	CodexHookEnded             CodexHookKind = "ended"
	CodexHookTurnStarted       CodexHookKind = "turnStarted"
	CodexHookTurnEnded         CodexHookKind = "turnEnded"
	CodexHookContinuationEnded CodexHookKind = "continuationEnded"
)

func (k CodexHookKind) Valid() bool {
	switch k {
	case CodexHookStarted, CodexHookResumed, CodexHookCleared, CodexHookCompacted, CodexHookForked, CodexHookEnded,
		CodexHookTurnStarted, CodexHookTurnEnded, CodexHookContinuationEnded:
		return true
	default:
		return false
	}
}
