package cli

import (
	"context"
	"errors"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func startWorkspaceBuiltinMember(ctx context.Context, root home.Root, id core.IdentityID, folder string, fresh bool) workspace.BuiltinRestoreStart {
	executable, err := os.Executable()
	if err != nil {
		return workspaceBuiltinStartFailure(err.Error())
	}
	if managed, err := install.ReadNativeInstallation(executable); err == nil {
		executable = managed.Launcher()
	}
	started, err := pty.StartMember(ctx, root, executable, pty.RelaunchArguments(id, fresh), folder)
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
	if !workspaceBuiltinStartVerified(ctx, root, id, started) {
		return workspace.BuiltinRestoreStart{Unconfirmed: true}
	}
	return workspace.BuiltinRestoreStart{}
}

// Do not infer a confirmed start from process status or a coincident live
// member. Re-observe the successor's exact committed binding and its peer.
func workspaceBuiltinStartVerified(ctx context.Context, root home.Root, id core.IdentityID, started pty.StartedMember) bool {
	if started.IdentityID != id {
		return false
	}
	records, err := storage.ReadWorkspacePreview(ctx, root, []core.IdentityID{id})
	if err != nil || len(records) != 1 {
		return false
	}
	record := records[0]
	binding := record.Binding
	if record.Identity.ID != id || binding == nil || binding.ID != started.BindingID ||
		binding.PaneID != started.Pane || binding.Server.Host != "pty" || binding.Server.Socket != started.Socket {
		return false
	}
	current, err := pty.ObserveMemberState(ctx, root, record.Identity, *binding)
	return err == nil && current.State == pty.MemberRunning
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
