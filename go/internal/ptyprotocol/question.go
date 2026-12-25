package ptyprotocol

// ActivateQuestion ends what `tmt attach` asks before it makes a member's tmux
// pane the active one of its window. A board that runs the command knows by it
// that the command waits, and sends ActivateYes when the person agrees.
const (
	ActivateQuestion = "Show it? [y/N] "
	ActivateYes      = "y\n"
)
