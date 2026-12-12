package remoteprotocol

import "fmt"

// Error is a Remote refusal with its stable wire code. Message is display
// text; Limit is the active session cap a signed eviction refusal reports.
type Error struct {
	Code    string
	Message string
	Limit   *int
}

// NewError returns a refusal with code and message and no limit.
func NewError(code, message string) *Error {
	return &Error{Code: code, Message: message}
}

func (e *Error) Error() string { return fmt.Sprintf("%s (%s)", e.Message, e.Code) }

// StateUnavailable is the generic durable-state failure. Its detail stays
// local; the code is all a remote caller learns.
func StateUnavailable(detail any) *Error {
	return NewError("REMOTE_STATE_UNAVAILABLE", fmt.Sprintf("Remote state database failed: %v.", detail))
}
