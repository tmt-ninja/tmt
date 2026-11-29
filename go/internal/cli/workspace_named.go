package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

type workspaceNamedReport struct {
	body any
	text string
}

func (r workspaceNamedReport) JSON() any                  { return r.body }
func (r workspaceNamedReport) HumanStream() output.Stream { return output.Stdout }
func (r workspaceNamedReport) ExitStatus() int            { return 0 }
func (r workspaceNamedReport) Human(w io.Writer) error {
	_, err := fmt.Fprintln(w, r.text)
	return err
}

func runWorkspaceNamed(root home.Root, inv invocation) output.Report {
	socket := inv.options["socket"]
	if !filepath.IsAbs(socket) || strings.ContainsRune(socket, 0) {
		return bindingFailure("USAGE_ERROR", "--socket requires an absolute tmux socket path.", 1)
	}
	name := inv.operands[0]
	if inv.path[1] == "save" {
		entry, err := workspace.SaveNamed(root, socket, name)
		if err != nil {
			return workspaceSnapshotFailure(err, "WORKSPACE_SAVE_UNAVAILABLE", false)
		}
		body := struct {
			Version int    `json:"version"`
			Host    string `json:"host"`
			Socket  string `json:"socket"`
			workspace.SnapshotEntry
		}{Version: 1, Host: "tmux", Socket: socket, SnapshotEntry: entry}
		age := time.Duration(max(0, wallClock{}.NowMs()-int64(entry.CapturedAtMs))) * time.Millisecond
		return workspaceNamedReport{body: body, text: fmt.Sprintf("Saved workspace %q (captured %s).", name, clistyle.RelativeTime(age))}
	}
	if err := workspace.RemoveNamed(root, socket, name); err != nil {
		return workspaceSnapshotFailure(err, "WORKSPACE_REMOVE_UNAVAILABLE", false)
	}
	body := struct {
		Version int    `json:"version"`
		Host    string `json:"host"`
		Socket  string `json:"socket"`
		Name    string `json:"name"`
		Removed bool   `json:"removed"`
	}{Version: 1, Host: "tmux", Socket: socket, Name: name, Removed: true}
	return workspaceNamedReport{body: body, text: fmt.Sprintf("Removed workspace %q.", name)}
}

func workspaceSnapshotFailure(err error, unavailable string, legacyLatest bool) *output.Failure {
	switch {
	case errors.Is(err, workspace.ErrInvalidSelector):
		return bindingFailure("USAGE_ERROR", err.Error(), 2)
	case errors.Is(err, fs.ErrNotExist):
		const message = "The selected workspace snapshot was not found."
		if legacyLatest {
			return bindingFailure(unavailable, message, 1)
		}
		return bindingFailure("WORKSPACE_SNAPSHOT_NOT_FOUND", message, 3)
	case errors.Is(err, workspace.ErrSnapshotExists):
		return bindingFailure("WORKSPACE_SNAPSHOT_EXISTS", err.Error(), 5)
	case errors.Is(err, workspace.ErrSnapshotLimit):
		return bindingFailure("WORKSPACE_SNAPSHOT_LIMIT", err.Error(), 1)
	case errors.Is(err, workspace.ErrSnapshotChanged):
		return bindingFailure("WORKSPACE_SNAPSHOT_CHANGED", err.Error(), 5)
	case errors.Is(err, workspace.ErrSnapshotBusy):
		return bindingFailure("WORKSPACE_BUSY", err.Error(), 5)
	default:
		return bindingFailure(unavailable, "Workspace snapshot unavailable: "+err.Error(), 1)
	}
}
