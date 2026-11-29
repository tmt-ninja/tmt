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
