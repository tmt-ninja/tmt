package cli

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

func registerWorkspaceGrammar() {
	command := grammar.child("workspace")
	restore := command.child("restore")
	restore.options = []string{"socket", "expect", "layout-only"}
	restore.operands = []operandSpec{optional("snapshot")}
	options = append(options, optionSpec{name: "layout-only", help: "Create only the saved layout and plain shells"})
	show := command.child("show")
	show.options = []string{"socket"}
	show.operands = []operandSpec{optional("snapshot")}
	list := command.child("ls")
	list.aliases = []string{"list"}
	list.options = []string{"socket"}
	for _, name := range []string{"save", "rm"} {
		cmd := command.child(name)
		cmd.options = []string{"socket"}
		cmd.operands = []operandSpec{required("name")}
	}
}

type workspaceInventory struct {
	Version   int                       `json:"version"`
	Host      string                    `json:"host"`
	Socket    string                    `json:"socket"`
	Snapshots []workspace.SnapshotEntry `json:"snapshots"`
}

func (r workspaceInventory) JSON() any                  { return r }
func (r workspaceInventory) HumanStream() output.Stream { return output.Stdout }
func (r workspaceInventory) ExitStatus() int            { return 0 }
func (r workspaceInventory) Human(w io.Writer) error {
	var lines strings.Builder
	fmt.Fprintf(&lines, "Workspace snapshots on %s:\n", r.Socket)
	now := wallClock{}.NowMs()
	for _, entry := range r.Snapshots {
		label, note := "latest", ""
		if entry.Name != nil {
			label = *entry.Name
		} else if entry.Generation != nil {
			label = *entry.Generation
		}
		if entry.Protected {
			note = ", protected"
		} else if entry.Shrink {
			note = ", shrink"
		}
		age := time.Duration(max(0, now-int64(entry.CapturedAtMs))) * time.Millisecond
		fmt.Fprintf(&lines, "  %s (captured %s; %d panes, %d agents%s)\n", label,
			clistyle.RelativeTime(age), entry.Panes, entry.Agents, note)
	}
	_, err := io.WriteString(w, lines.String())
	return err
}

func runWorkspaceInventory(root home.Root, inv invocation) output.Report {
	socket := inv.options["socket"]
	if !filepath.IsAbs(socket) || strings.ContainsRune(socket, '\x00') {
		return bindingFailure("USAGE_ERROR", "--socket requires an absolute tmux socket path.", 1)
	}
	entries, err := workspace.Inventory(root, socket)
	if err != nil {
		return workspaceSnapshotFailure(err, "WORKSPACE_LIST_UNAVAILABLE", false)
	}
	return workspaceInventory{Version: 1, Host: "tmux", Socket: socket, Snapshots: entries}
}
