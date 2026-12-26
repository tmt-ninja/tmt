package cli

import (
	"context"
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

func runWorkspaceNamed(ctx context.Context, root home.Root, inv invocation, builtin bool) output.Report {
	server := inv.server()
	host, socket := server.Host, server.Socket
	if builtin {
		host = "pty"
	} else if !filepath.IsAbs(socket) || strings.ContainsRune(socket, 0) {
		return bindingFailure("USAGE_ERROR", "--socket requires the absolute path of a terminal server's socket.", 1)
	}
	name := inv.operands[0]
	if inv.path[1] == "save" {
		var entry workspace.SnapshotEntry
		var err error
		if builtin {
			entry, err = workspace.SaveBuiltinNamed(root, name)
		} else {
			entry, err = workspace.SaveNamed(root, server.Address(), name)
		}
		if err != nil {
			return workspaceSnapshotFailure(err, "WORKSPACE_SAVE_UNAVAILABLE", false)
		}
		body := struct {
			Version int    `json:"version"`
			Host    string `json:"host"`
			Socket  string `json:"socket,omitempty"`
			workspace.SnapshotEntry
			unsavedMembers
		}{Version: 1, Host: host, Socket: socket, SnapshotEntry: entry, unsavedMembers: readUnsaved(ctx, root)}
		age := time.Duration(max(0, wallClock{}.NowMs()-int64(entry.CapturedAtMs))) * time.Millisecond
		return workspaceNamedReport{body: body, text: strings.TrimSuffix(fmt.Sprintf("Saved workspace %q (captured %s).\n%s", name, clistyle.RelativeTime(age), body.text()), "\n")}
	}
	var err error
	if builtin {
		err = workspace.RemoveBuiltinNamed(root, name)
	} else {
		err = workspace.RemoveNamed(root, server.Address(), name)
	}
	if err != nil {
		return workspaceSnapshotFailure(err, "WORKSPACE_REMOVE_UNAVAILABLE", false)
	}
	body := struct {
		Version int    `json:"version"`
		Host    string `json:"host"`
		Socket  string `json:"socket,omitempty"`
		Name    string `json:"name"`
		Removed bool   `json:"removed"`
	}{Version: 1, Host: host, Socket: socket, Name: name, Removed: true}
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
