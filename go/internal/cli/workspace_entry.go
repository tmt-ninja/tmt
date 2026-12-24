package cli

import (
	"context"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

func (app application) workspaceCommand(ctx context.Context, root home.Root, inv invocation, stderr io.Writer) output.Report {
	var declined []string
	app.declined = &declined
	report := app.workspaceReport(ctx, root, inv, stderr)
	if len(declined) == 0 {
		return report
	}
	return declinedRestore{report, declined}
}

func (app application) workspaceReport(ctx context.Context, root home.Root, inv invocation, stderr io.Writer) output.Report {
	if len(inv.path) != 2 {
		return nil
	}
	if failure := workspaceValueFailure(inv); failure != nil {
		return failure
	}
	_, hostSet := inv.options["host"]
	socket, socketSet := inv.options["socket"]
	if socketSet && socket != "" && !filepath.IsAbs(socket) {
		// The stores are named by the absolute path, which is no reason to ask for it.
		if absolute, err := filepath.Abs(socket); err == nil {
			inv.options = maps.Clone(inv.options)
			inv.options["socket"] = absolute
		}
	}
	if inv.path[1] != "rm" && !inv.has("layout-only") {
		// All of them read the members' current records from the store. A list
		// and a save say themselves when they cannot compare them.
		if err := storage.Upgrade(ctx, root); err != nil && (inv.path[1] == "show" || inv.path[1] == "restore") {
			code, nothing := "WORKSPACE_PLAN_UNAVAILABLE", ""
			if inv.path[1] == "restore" {
				code, nothing = "WORKSPACE_RESTORE_UNAVAILABLE", " Nothing was restored."
			}
			return bindingFailure(code, "Could not open the TMT store: "+strings.TrimSuffix(err.Error(), ".")+"."+nothing, 1)
		}
	}
	if hostSet && inv.path[1] == "restore" {
		inv.options = maps.Clone(inv.options)
		return app.runWorkspaceOpen(ctx, root, inv, stderr)
	}
	if !hostSet && !socketSet && inv.path[1] == "restore" && !inv.has("layout-only") {
		inv.options = maps.Clone(inv.options)
		if inv.options == nil {
			inv.options = make(map[string]string)
		}
		return app.runGuidedRestore(ctx, root, inv, stderr)
	}
	if !hostSet && !socketSet && inv.path[1] == "restore" {
		return app.runLayoutOnlyRestore(ctx, root, inv, stderr)
	}
	builtin, implicit := hostSet, false
	if !hostSet && !socketSet {
		selection, failure := app.externalFocusSelection(ctx, root)
		if failure != nil {
			return failure
		}
		if selection.Caller != nil && (inv.path[1] == "save" || inv.path[1] == "rm") {
			host := selection.Caller.Server.Host
			return bindingFailure("WORKSPACE_HOST_UNSUPPORTED", fmt.Sprintf(
				"%s does not save the layout of %s, so there is no workspace of this host to %s. Nothing was changed. To %s one of the built-in host, add --host pty; for a tmux server, add --socket PATH.",
				flavor.Binary, host, map[string]string{"save": "name", "rm": "remove"}[inv.path[1]], inv.path[1]), 1)
		}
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
				return bindingFailure("WORKSPACE_SELECTION_REQUIRED", "TMUX does not name a tmux server here, so nothing was read or changed. Add --socket PATH with the server's socket, or --host pty for the built-in host.", 1)
			}
			inv.options = maps.Clone(inv.options)
			if inv.options == nil {
				inv.options = make(map[string]string)
			}
			inv.options["socket"] = socket
		}
	}
	if inv.path[1] == "show" || inv.path[1] == "restore" && !inv.has("layout-only") {
		// Both read the members' current records from the store.
		if err := storage.Upgrade(ctx, root); err != nil {
			code, nothing := "WORKSPACE_PLAN_UNAVAILABLE", ""
			if inv.path[1] == "restore" {
				code, nothing = "WORKSPACE_RESTORE_UNAVAILABLE", " Nothing was restored."
			}
			return bindingFailure(code, "Could not open the TMT store: "+strings.TrimSuffix(err.Error(), ".")+"."+nothing, 1)
		}
	}
	switch inv.path[1] {
	case "ls":
		return runWorkspaceInventory(ctx, root, inv, builtin, implicit)
	case "save", "rm":
		return runWorkspaceNamed(ctx, root, inv, builtin)
	case "show":
		if builtin {
			return runBuiltinWorkspacePreview(ctx, root, inv, implicit)
		}
		return app.runWorkspacePreview(ctx, root, inv)
	case "restore":
		return app.runWorkspaceRestore(ctx, root, inv, stderr)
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
	if host, ok := inv.options["host"]; ok && host != "pty" && inv.path[1] != "restore" {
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
