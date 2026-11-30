package cli

import (
	"context"
	"io"
	"maps"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

func (app application) workspaceCommand(ctx context.Context, root home.Root, inv invocation, stderr io.Writer) output.Report {
	if len(inv.path) != 2 {
		return nil
	}
	host, hostSet := inv.options["host"]
	_, socketSet := inv.options["socket"]
	if hostSet && (host != "pty" || socketSet) {
		return bindingFailure("USAGE_ERROR", "--host must be pty and cannot be combined with --socket.", 2)
	}
	builtin, implicit := hostSet, false
	if !hostSet && !socketSet {
		lookup := app.caller.lookup
		if lookup == nil {
			lookup = invoke.LookupEnv
		}
		tmux, _ := lookup("TMUX")
		if tmux == "" {
			builtin, implicit = true, true
		} else {
			socket, _, _, ok := parseTmuxClaim(tmux)
			if !ok {
				return bindingFailure("WORKSPACE_SELECTION_REQUIRED", "Select the original tmux socket with --socket PATH.", 1)
			}
			inv.options = maps.Clone(inv.options)
			if inv.options == nil {
				inv.options = make(map[string]string)
			}
			inv.options["socket"] = socket
		}
	}
	switch inv.path[1] {
	case "ls":
		return runWorkspaceInventory(root, inv, builtin, implicit)
	case "save", "rm":
		return runWorkspaceNamed(root, inv, builtin)
	case "show":
		if builtin {
			return runBuiltinWorkspacePreview(ctx, root, inv, implicit)
		}
		return app.runWorkspacePreview(ctx, root, inv)
	case "restore":
		if inv.has("fresh") && !hostSet || hostSet && inv.has("layout-only") {
			return bindingFailure("USAGE_ERROR", "--fresh requires --host pty and --layout-only cannot be used with --host pty.", 2)
		}
		if builtin && !inv.has("layout-only") {
			return app.runBuiltinWorkspaceRestore(ctx, root, inv, stderr)
		}
		if !builtin && inv.has("layout-only") {
			return app.runWorkspaceRestore(ctx, root, inv, stderr)
		}
	}
	return nil
}
