package pty

import "github.com/tmt-ninja/tmt/go/internal/core"

// RelaunchArguments mirrors native pty/launch.rs::relaunch_arguments for
// ordinary Core resume re-entry into a built-in member, headless as it was.
func RelaunchArguments(id core.IdentityID, fresh, headless bool) []string {
	args := []string{"resume", "--host", core.BuiltinHostWord(headless)}
	if fresh {
		args = append(args, "--new")
	}
	return append(args, "--", string(id))
}
