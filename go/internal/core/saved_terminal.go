package core

// SavedTerminal is retained command metadata and its current board placement.
type SavedTerminal struct {
	ID                  string
	Revision            uint64
	Command, Cwd        string
	StartedMs, EndedMs  uint64
	ExitCode, Signal    *int32
	TimedOut, Truncated bool
	RoomID              *RoomID
	IdentityID          *IdentityID
}

// SavedTerminalOutput adds the exact retained output to its metadata snapshot.
type SavedTerminalOutput struct {
	SavedTerminal
	Stdout, Stderr []byte
}

// SavedTerminalPlacement requests a local, room or member display parent.
type SavedTerminalPlacement struct {
	RoomID     *RoomID
	IdentityID *IdentityID
}

// KeepSavedCommand carries the adapter's admitted command result. ID and
// placement are separate from the result's metadata. A nil expected revision
// creates a terminal. An exact ID/run replay returns its stored metadata.
type KeepSavedCommand struct {
	ID, RunID        string
	ExpectedRevision *uint64
	Output           SavedTerminalOutput
	Placement        SavedTerminalPlacement
}

type SavedTerminalFailureCode string

const (
	SavedTerminalNotFound         SavedTerminalFailureCode = "TERMINAL_SAVED_NOT_FOUND"
	SavedTerminalRevisionConflict SavedTerminalFailureCode = "TERMINAL_SAVED_REVISION_CONFLICT"
	SavedTerminalLimit            SavedTerminalFailureCode = "TERMINAL_SAVED_LIMIT"
)

type SavedTerminalFailure struct {
	Code SavedTerminalFailureCode
}

func (e *SavedTerminalFailure) Error() string { return string(e.Code) }
