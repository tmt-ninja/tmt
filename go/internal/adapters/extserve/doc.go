// Package extserve is the background startup of an extension's serve, written
// once for every product (contracts/extension-serve-v1.md).
//
// A human serve starts a detached worker (its own executable, its own
// session, a private socket pair as stdin) and returns after one typed Ready
// record under one startup deadline. The launcher's one-byte Accept is its
// no-kill cutoff: before it, a cancelled start is cleaned up and the launcher
// waits for its own worker's confirmed exit; after it, nothing is cleaned up,
// killed or retried. Only the exact unreaped child is ever signalled. A held
// serve lock is a second start, and one bounded failure record covers what the
// launcher can no longer receive.
//
// The package has no product names, paths, ports or policy. A product passes
// its program and arguments, the readiness validator, the failure-record
// file, its unconfirmed and cancelled errors and its Timing.
package extserve

import "time"

// StartupError is a typed startup failure, as the product reports it.
type StartupError struct {
	Code    string
	Message string
	// Hint is optional; nil is no hint.
	Hint *string
}

// NewStartupError is an error without a hint.
func NewStartupError(code, message string) *StartupError {
	return &StartupError{Code: code, Message: message}
}

// WithHint returns a copy with hint set.
func (e *StartupError) WithHint(hint string) *StartupError {
	copied := *e
	copied.Hint = &hint
	return &copied
}

func (e *StartupError) Error() string { return e.Code + ": " + e.Message }

func (e *StartupError) clone() *StartupError {
	copied := *e
	return &copied
}

// Timing is the bounds a product chooses for its startup.
type Timing struct {
	// Startup is one absolute admission deadline for the whole handoff.
	Startup time.Duration
	// CleanupWait is how long the launcher waits for its own worker's
	// confirmed exit after a cancel.
	CleanupWait time.Duration
	// RecordBytes is the most bytes of one private record, header included.
	RecordBytes int
}

// Handshake is what a product says when the handoff cannot settle, and the
// bounds it runs under.
type Handshake struct {
	// Unconfirmed: the handoff could not be confirmed; the serve may or may
	// not run.
	Unconfirmed StartupError
	// Cancelled: startup ended before the handoff, by a signal.
	Cancelled StartupError
	Timing    Timing
}
