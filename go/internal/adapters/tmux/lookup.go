package tmux

import "errors"

// PaneLookupExited is native tmux/mod.rs resolve_target's absent target
// (:696-711): a display-message that ran and exited with a status is no
// pane. runCommandWithin creates commandExit only when the runner returns
// no error. A failed wait or unconfirmed cleanup is a commandFailure.
// A caller still checks
// PaneLookupSocketPermissionDenied first, which native reports as an error.
func PaneLookupExited(err error) bool {
	var exit *commandExit
	return errors.As(err, &exit) && exit.op == "display-message" && exit.status > 0
}
