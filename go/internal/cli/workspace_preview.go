package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

type workspacePreviewReport struct {
	snapshot workspace.Snapshot
	preview  workspace.Preview
	nowMs    int64
}

func (r workspacePreviewReport) JSON() any                  { return r.preview }
func (r workspacePreviewReport) HumanStream() output.Stream { return output.Stdout }
func (r workspacePreviewReport) ExitStatus() int            { return 0 }

func (r workspacePreviewReport) Human(w io.Writer) error {
	var text strings.Builder
	age := time.Duration(max(0, r.nowMs-int64(r.snapshot.CapturedAtMs))) * time.Millisecond
	fmt.Fprintf(&text, "Workspace on %s (captured %s)\n", r.snapshot.Server.Socket, clistyle.RelativeTime(age))

	windows := make(map[string]workspace.SnapshotWindow, len(r.snapshot.Windows))
	for _, window := range r.snapshot.Windows {
		windows[window.ID] = window
	}
	panesByWindow := make(map[string][]int, len(windows))
	for index, pane := range r.snapshot.Panes {
		panesByWindow[pane.Window] = append(panesByWindow[pane.Window], index)
	}
	for index, session := range r.snapshot.Sessions {
		tmux := r.snapshot.Server.Host == "" // the only host whose sessions and layouts are restored
		fmt.Fprintf(&text, "  session %q", session.Name)
		if tmux {
			fmt.Fprintf(&text, ": %s", r.preview.Sessions[index].Action)
		}
		text.WriteByte('\n')
		for _, link := range session.Windows {
			window := windows[link.Window]
			fmt.Fprintf(&text, "    window %d %q", link.Index, window.Name)
			if tmux {
				fmt.Fprintf(&text, ": layout %s", window.Layout)
			}
			text.WriteByte('\n')
			for _, index := range panesByWindow[window.ID] {
				pane, planned := r.snapshot.Panes[index], r.preview.Panes[index]
				fmt.Fprintf(&text, "      pane %d in %q: %s", pane.Index, pane.Cwd, workspacePaneDescription(planned.Action))
				if planned.Identity != nil {
					fmt.Fprintf(&text, " (%q)", planned.Identity.Name)
				}
				if pane.Identity != nil && pane.Identity.Unverified != nil {
					text.WriteString(" (saved from TMT's record; the pane did not prove it)")
				}
				text.WriteByte('\n')
				if pane.Command != nil {
					text.WriteString("        argv: [")
					for index, arg := range pane.Command.Argv {
						if index > 0 {
							text.WriteString(", ")
						}
						fmt.Fprintf(&text, "%q", arg)
					}
					text.WriteString("]\n")
				}
			}
		}
	}
	text.WriteString("Preview only; recovery rechecks live state before each effect.\n")
	_, err := io.WriteString(w, text.String())
	return err
}

func workspacePaneDescription(action string) string {
	switch action {
	case "relaunch_command":
		return "relaunch recorded command"
	case "identity_missing":
		return "identity missing"
	case "no_remembered_session":
		return "no remembered session"
	case "resumable":
		return "resume remembered session"
	case "stale_requires_retry":
		return "stale remembered session"
	case "floating":
		return "floating pane, not restored"
	default:
		return action
	}
}

// workspaceCurrentSessions distinguishes an absent socket (no names to avoid)
// from one whose name inventory could not be observed.
func (app application) workspaceCurrentSessions(ctx context.Context, socket string) []string {
	if _, err := os.Lstat(socket); errors.Is(err, os.ErrNotExist) {
		return []string{}
	}
	if app.tmux == nil {
		return nil
	}
	client, err := app.tmux()
	if err != nil {
		return nil
	}
	names, err := client.WorkspaceSessionNames(ctx, socket)
	if err != nil {
		return nil
	}
	return names
}

func (app application) runWorkspacePreview(ctx context.Context, root home.Root, inv invocation) output.Report {
	server := inv.server()
	socket := server.Socket
	if !filepath.IsAbs(socket) || strings.ContainsRune(socket, 0) {
		return bindingFailure("USAGE_ERROR", "--socket requires the absolute path of a terminal server's socket.", 1)
	}
	var name *string
	var selector string
	if len(inv.operands) != 0 {
		selector = inv.operands[0]
		name = &selector
	}
	document, err := workspace.Acquire(root, server.Address(), selector, "")
	if err != nil {
		return workspaceSnapshotFailure(err, "WORKSPACE_PLAN_UNAVAILABLE", name == nil)
	}

	hostCtx, cancel := context.WithTimeout(ctx, workspace.CaptureBudget)
	defer cancel()
	records, err := workspace.ReadPreviewRecords(ctx, root, document.Snapshot)
	if err != nil {
		return bindingFailure("WORKSPACE_PLAN_UNAVAILABLE", "Could not read the workspace plan: "+err.Error(), 1)
	}
	var current []string // only tmux restores into sessions by name
	if server.Host == "tmux" {
		current = app.workspaceCurrentSessions(hostCtx, socket)
	}
	preview, err := workspace.BuildPreview(document, name, records, current, refuseSavedCommand)
	if err != nil {
		return bindingFailure("WORKSPACE_PLAN_UNAVAILABLE", "Could not encode the workspace plan: "+err.Error(), 1)
	}
	return workspacePreviewReport{snapshot: document.Snapshot, preview: preview, nowMs: wallClock{}.NowMs()}
}

func (app application) workspaceCapture(root home.Root) workspace.CaptureSocket {
	if app.tmux == nil {
		return nil
	}
	return func(ctx context.Context, server workspace.SnapshotServer) (workspace.Snapshot, error) {
		client, err := app.tmux()
		if err != nil {
			return workspace.Snapshot{}, err
		}
		return workspace.ObserveSnapshot(ctx, root, server, client)
	}
}

type workspaceSocketHint struct {
	*output.Failure
	sockets []string
}

func (r workspaceSocketHint) JSON() any {
	return map[string]any{
		"error": map[string]string{
			"code": r.Code, "message": r.Message, "suggestion": r.Suggestion,
		},
		"socketStores": r.sockets,
	}
}

func runBuiltinWorkspacePreview(ctx context.Context, root home.Root, inv invocation, implicit bool) output.Report {
	var selector string
	if len(inv.operands) != 0 {
		selector = inv.operands[0]
	}
	document, err := workspace.AcquireBuiltin(root, selector)
	if err != nil {
		if implicit && errors.Is(err, fs.ErrNotExist) {
			entries, inventoryErr := workspace.InventoryBuiltin(root)
			if inventoryErr == nil && len(entries) == 0 {
				if saved := workspace.AllServers(root); len(saved) != 0 {
					sockets := make([]string, 0, len(saved))
					for _, server := range saved {
						sockets = append(sockets, server.Socket)
					}
					failure := bindingFailure("WORKSPACE_SNAPSHOT_NOT_FOUND",
						"No built-in member snapshot exists. Nothing was changed.", 3)
					failure.Suggestion = saved[0].Host + " workspace snapshots exist; select one with " +
						flavor.Binary + " workspace show --socket " + core.CommandWord(sockets[0])
					return workspaceSocketHint{Failure: failure, sockets: sockets}
				}
			}
		}
		return workspaceSnapshotFailure(err, "WORKSPACE_PLAN_UNAVAILABLE", false)
	}
	preview, err := document.Preview(ctx, root)
	if err != nil {
		return bindingFailure("WORKSPACE_PLAN_UNAVAILABLE", "Could not read the workspace plan: "+err.Error(), 1)
	}
	age := time.Duration(max(0, wallClock{}.NowMs()-int64(preview.CapturedAtMs))) * time.Millisecond
	var lines strings.Builder
	fmt.Fprintf(&lines, "Built-in members (captured %s):", clistyle.RelativeTime(age))
	for _, member := range preview.Members {
		folder := "(folder unknown)"
		if member.Cwd != nil {
			folder = *member.Cwd
		}
		fmt.Fprintf(&lines, "\n  %s  %s  %s", member.Name, strings.ReplaceAll(member.Action, "_", " "), folder)
		if member.Headless {
			lines.WriteString("  (saved without a terminal)")
		}
	}
	return workspaceNamedReport{body: preview, text: lines.String()}
}
