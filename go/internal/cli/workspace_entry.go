package cli

import (
	"context"
	"fmt"
	"io"
	"maps"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

func (app application) workspaceCommand(ctx context.Context, root home.Root, inv invocation, stderr io.Writer) output.Report {
	if len(inv.path) != 2 {
		return nil
	}
	if failure := workspaceValueFailure(inv); failure != nil {
		return failure
	}
	_, hostSet := inv.options["host"]
	_, socketSet := inv.options["socket"]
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
		if !builtin {
			return app.runWorkspaceRestore(ctx, root, inv, stderr)
		}
	}
	return nil
}

// workspaceValueFailure is native grammar/workspace.rs's value parsers, which
// clap applies while parsing: SnapshotName for save and rm, SnapshotSelector
// for show and restore, the --expect digest and the built-in --host.
func workspaceValueFailure(inv invocation) *output.Failure {
	invalid := func(value, argument, reason string) *output.Failure {
		return bindingFailure("USAGE_ERROR", fmt.Sprintf("error: invalid value '%s' for '%s': %s\n", value, argument, reason), 1)
	}
	if host, ok := inv.options["host"]; ok && host != "pty" {
		return invalid(host, "--host <HOST>", "Expected pty.")
	}
	if len(inv.operands) > 0 {
		value := inv.operands[0]
		switch inv.path[1] {
		case "save", "rm":
			if !workspace.ValidSnapshotName(value) {
				return invalid(value, "<NAME>", snapshotNameRule)
			}
		case "show", "restore":
			if strings.HasPrefix(value, "g:") {
				if !workspace.ValidGenerationID(value) {
					return invalid(value, "[SNAPSHOT]", "Expected a workspace generation selector g:<sha256>.")
				}
			} else if !workspace.ValidSnapshotName(value) {
				return invalid(value, "[SNAPSHOT]", snapshotNameRule)
			}
		}
	}
	if expect, ok := inv.options["expect"]; ok && !workspace.ValidGenerationID("g:"+expect) {
		return invalid(expect, "--expect <DIGEST>", "Expected a 64-character lowercase SHA-256 digest.")
	}
	return nil
}

const snapshotNameRule = "Snapshot names require 1–64 lowercase ASCII letters, digits, underscores or hyphens, starting with a letter or digit; latest is reserved."
