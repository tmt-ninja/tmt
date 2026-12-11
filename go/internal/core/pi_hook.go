package core

// PiHookKind distinguishes lifecycle events from Pi prompt and turn hooks.
type PiHookKind string

const (
	PiHookStarted PiHookKind = "started"
	PiHookResumed PiHookKind = "resumed"
	PiHookCleared PiHookKind = "cleared"
	PiHookForked  PiHookKind = "forked"
	PiHookEnded   PiHookKind = "ended"
)

func (kind PiHookKind) Valid() bool {
	switch kind {
	case PiHookStarted, PiHookResumed, PiHookCleared, PiHookForked, PiHookEnded:
		return true
	default:
		return false
	}
}
