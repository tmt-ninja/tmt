package cli

import (
	"context"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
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
	if inv.combinedRestore() {
		return app.combinedWorkspace(ctx, root, inv, stderr)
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
	if server := workspace.SavedServer(root, socket); inv.path[1] == "restore" && server.Host != "tmux" {
		if inv.has("layout-only") {
			return layoutOnlyElsewhere(inv, server.Host)
		}
		// A host with a driver opens panes; only tmux takes a whole layout.
		inv.options = maps.Clone(inv.options)
		inv.options["socket"], inv.options["host"] = server.Socket, server.Host
		return app.runWorkspaceOpen(ctx, root, inv, stderr)
	}
	builtin, implicit := inv.options["host"] == "pty", false
	if inv.path[1] != "restore" && !builtin {
		server, failure := app.workspaceServer(ctx, root, inv)
		if failure != nil {
			return failure
		}
		if server.Host == "pty" {
			builtin, implicit = true, true
		} else {
			inv.options = maps.Clone(inv.options)
			if inv.options == nil {
				inv.options = make(map[string]string)
			}
			inv.options["socket"], inv.options["host"] = server.Socket, server.Host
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

// workspaceServer is the server whose saved workspaces a command reads or
// changes: the named one, else the caller's own, else the built-in host.
func (app application) workspaceServer(ctx context.Context, root home.Root, inv invocation) (workspace.RecordedServer, *output.Failure) {
	var none workspace.RecordedServer
	name, hostSet := inv.options["host"]
	if socket, set := inv.options["socket"]; set {
		return workspace.SavedServer(root, socket), nil
	}
	lookup := app.caller.lookup
	if lookup == nil {
		lookup = invoke.LookupEnv
	}
	selection, failure := app.externalFocusSelection(ctx, root)
	if failure != nil {
		return none, failure
	}
	saved := workspace.AllServers(root)
	if caller := selection.Caller; caller != nil && (!hostSet || caller.Server.Host == name) {
		own := workspace.RecordedServer{Host: caller.Server.Host, Socket: caller.Server.Socket}
		if slices.Contains(saved, own) {
			return own, nil
		}
		if !hostSet && (inv.path[1] == "save" || inv.path[1] == "rm") {
			return none, bindingFailure("WORKSPACE_HOST_UNSUPPORTED", fmt.Sprintf(
				"%s has saved no workspace of %s yet, so there is none to %s. Nothing was changed. To %s one of the built-in host, add --host pty; for another terminal server, add --socket PATH.",
				flavor.Binary, own.Host, map[string]string{"save": "name", "rm": "remove"}[inv.path[1]], inv.path[1]), 1)
		}
	}
	if hostSet {
		if own := (workspace.RecordedServer{Host: "tmux", Socket: callerTmuxSocket(lookup)}); name == "tmux" && slices.Contains(saved, own) {
			return own, nil
		}
		saved = slices.DeleteFunc(saved, func(server workspace.RecordedServer) bool { return server.Host != name })
		switch len(saved) {
		case 0:
			return none, bindingFailure("WORKSPACE_SNAPSHOT_NOT_FOUND", fmt.Sprintf(
				"%s has saved no workspace of %s here, so nothing was read or changed. To see the others, run %[1]s workspace restore, which lists them first.", flavor.Binary, name), 3)
		case 1:
			return saved[0], nil
		}
		var choices strings.Builder
		for _, server := range saved {
			fmt.Fprintf(&choices, "\n  %s", server.Socket)
		}
		return none, bindingFailure("WORKSPACE_SELECTION_REQUIRED", fmt.Sprintf(
			"Several servers of %s have saved workspaces, so nothing was read or changed. Name the one you want with --socket in place of --host:%s", name, choices.String()), 1)
	}
	tmux, _ := lookup("TMUX")
	if tmux == "" {
		return workspace.RecordedServer{Host: "pty"}, nil
	}
	socket, _, _, ok := parseTmuxClaim(tmux)
	if !ok {
		return none, bindingFailure("WORKSPACE_SELECTION_REQUIRED", "TMUX does not name a tmux server here, so nothing was read or changed. Add --socket PATH with the server's socket, or --host pty for the built-in host.", 1)
	}
	return workspace.RecordedServer{Host: "tmux", Socket: socket}, nil
}

// server is the terminal server that workspaceReport chose.
func (inv invocation) server() workspace.RecordedServer {
	return workspace.RecordedServer{Host: inv.options["host"], Socket: inv.options["socket"]}
}

func layoutOnlyElsewhere(inv invocation, host string) *output.Failure {
	name, why := host, "only opens panes in tabs of their own"
	if host == "pty" {
		name, why = "the built-in host", "has no layout"
	}
	return bindingFailure("WORKSPACE_SNAPSHOT_NOT_FOUND", fmt.Sprintf(
		"This saved workspace is of %s, which %s, so nothing was restored. To start its members, run %s",
		name, why, restoreCommand(invocation{operands: inv.operands}, "--host "+host)), 3)
}

// workspaceValueFailure is native grammar/workspace.rs's value parsers, which
// clap applies while parsing: SnapshotName for save and rm, SnapshotSelector
// for show and restore, the --expect digest and the built-in --host.
func workspaceValueFailure(inv invocation) *output.Failure {
	invalid := func(value, argument, reason string) *output.Failure {
		return bindingFailure("USAGE_ERROR", fmt.Sprintf("error: invalid value '%s' for '%s': %s\n", value, argument, reason), 1)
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
