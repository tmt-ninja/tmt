package cli

import (
	"context"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/adapters/interrupt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// restoreStopped is the exit status of a restore that a person ended.
const restoreStopped = 130

// restoreStoppedText is the last word of a stopped restore.
const restoreStoppedText = "Stopped. What is open stays open. Run " + flavor.Binary +
	" workspace restore again; it goes on from here.\n"

// interruptRestore ends the context at the first Ctrl-C, so the call under way
// is finished and the report still says what is there. A second one ends the
// program at once.
func interruptRestore(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, stop := interrupt.NotifyTermination(ctx)
	context.AfterFunc(ctx, stop)
	return ctx, stop
}

// restoreHeld marks the context of a restore that holds the lock.
type restoreHeld struct{}

// beginRestore starts the part of a restore that opens something. Every
// question is answered by then, and only one restore at a time gets here.
//
// A restore of several hosts holds the lock for all of them, and its context
// tells the restore of each host so.
func beginRestore(ctx context.Context, root home.Root) (context.Context, func(), *output.Failure) {
	if ctx.Value(restoreHeld{}) != nil {
		ctx, stop := interruptRestore(ctx)
		return ctx, stop, nil
	}
	release, err := workspace.LockRestore(root)
	if errors.Is(err, workspace.ErrRestoreRunning) {
		return nil, nil, bindingFailure("WORKSPACE_RESTORE_RUNNING", "Another restore is still running, and it brings back the same members, so this one opened nothing. "+
			"Wait until it has ended; then run "+flavor.Binary+" ls, and restore again if somebody is missing.", 1)
	}
	if err != nil {
		return nil, nil, bindingFailure("WORKSPACE_RESTORE_UNAVAILABLE", "Nothing was restored: "+err.Error(), 1)
	}
	ctx, stop := interruptRestore(context.WithValue(ctx, restoreHeld{}, true))
	return ctx, func() { stop(); release() }, nil
}
