package cli

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

func startWorkspaceBuiltinMember(ctx context.Context, root home.Root, id core.IdentityID, folder string, fresh bool) workspace.BuiltinRestoreStart {
	// Native workspace_restore_command/builtin.rs execute: core_executable::selected.
	executable, err := invoke.CoreExecutable()
	if err != nil {
		return workspaceBuiltinStartFailure(err.Error())
	}
	headless, err := storage.MemberHeadless(ctx, root, id)
	if err != nil {
		return workspaceBuiltinStartFailure(err.Error())
	}
	started, err := pty.StartMember(ctx, root, executable, pty.RelaunchArguments(id, fresh, headless), folder)
	var exited *pty.LaunchExited
	var unconfirmed *pty.LaunchUnconfirmed
	switch {
	case errors.As(err, &exited):
		// A known exit, even status zero, carries no committed marker.
		return workspaceBuiltinStartFailure(exited.Output)
	case errors.As(err, &unconfirmed):
		return workspace.BuiltinRestoreStart{Unconfirmed: true}
	case err != nil:
		return workspaceBuiltinStartFailure(err.Error())
	}
	// StartMember accepts the marker only from the launched supervisor.
	// ConfirmMemberLaunch checks the exact binding and peer after closing
	// SQLite before releasing that marker to the supervisor's callers.
	if started.IdentityID != id {
		return workspace.BuiltinRestoreStart{Unconfirmed: true}
	}
	return workspace.BuiltinRestoreStart{}
}

// Keep the same last 2048 bytes on a character boundary as native
// workspace_restore_command::builtin::tail.
func workspaceBuiltinStartFailure(output string) workspace.BuiltinRestoreStart {
	text := strings.TrimSpace(strings.ToValidUTF8(output, "\uFFFD"))
	if start := len(text) - 2048; start > 0 {
		for !utf8.RuneStart(text[start]) {
			start++
		}
		text = text[start:]
	}
	return workspace.BuiltinRestoreStart{FailureTail: &text}
}
