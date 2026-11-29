package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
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
		fmt.Fprintf(&text, "  session %q: %s\n", session.Name, r.preview.Sessions[index].Action)
		for _, link := range session.Windows {
			window := windows[link.Window]
			fmt.Fprintf(&text, "    window %d %q: layout %s\n", link.Index, window.Name, window.Layout)
			for _, index := range panesByWindow[window.ID] {
				pane, planned := r.snapshot.Panes[index], r.preview.Panes[index]
				fmt.Fprintf(&text, "      pane %d in %q: %s", pane.Index, pane.Cwd, workspacePaneDescription(planned.Action))
				if planned.Identity != nil {
					fmt.Fprintf(&text, " (%q)", planned.Identity.Name)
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
	socket := inv.options["socket"]
	if !filepath.IsAbs(socket) || strings.ContainsRune(socket, 0) {
		return bindingFailure("USAGE_ERROR", "--socket requires an absolute tmux socket path.", 1)
	}
	var name *string
	var selector string
	if len(inv.operands) != 0 {
		selector = inv.operands[0]
		name = &selector
	}
	document, err := workspace.Acquire(root, socket, selector, "")
	switch {
	case errors.Is(err, workspace.ErrInvalidSelector):
		return bindingFailure("USAGE_ERROR", err.Error(), 2)
	case errors.Is(err, os.ErrNotExist):
		const message = "The selected workspace snapshot was not found."
		if name != nil {
			return bindingFailure("WORKSPACE_SNAPSHOT_NOT_FOUND", message, 3)
		}
		return bindingFailure("WORKSPACE_PLAN_UNAVAILABLE", message, 1)
	case err != nil:
		return bindingFailure("WORKSPACE_PLAN_UNAVAILABLE", "Workspace snapshot unavailable: "+err.Error(), 1)
	}

	hostCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	var ids []core.IdentityID
	for _, pane := range document.Snapshot.Panes {
		if pane.Identity != nil {
			ids = append(ids, core.IdentityID(pane.Identity.ID))
		}
	}
	rows, err := storage.ReadWorkspacePreview(ctx, root, ids)
	if err != nil {
		return bindingFailure("WORKSPACE_PLAN_UNAVAILABLE", "Could not read the workspace plan: "+err.Error(), 1)
	}
	records := make([]workspace.PreviewRecord, 0, len(rows))
	for _, row := range rows {
		records = append(records, workspace.PreviewRecord{
			Identity: row.Identity, Remembered: row.Remembered, Channel: row.Channel,
		})
	}
	preview, err := workspace.BuildPreview(document, name, records, app.workspaceCurrentSessions(hostCtx, socket))
	if err != nil {
		return bindingFailure("WORKSPACE_PLAN_UNAVAILABLE", "Could not encode the workspace plan: "+err.Error(), 1)
	}
	return workspacePreviewReport{snapshot: document.Snapshot, preview: preview, nowMs: wallClock{}.NowMs()}
}
