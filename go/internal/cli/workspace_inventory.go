package cli

import (
	"context"
	"fmt"
	"io"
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

func registerWorkspaceGrammar() {
	command := grammar.child("workspace")
	restore := command.child("restore")
	restore.options = []string{"socket", "host", "expect", "layout-only", "fresh"}
	restore.operands = []operandSpec{optional("snapshot")}
	options = append(options,
		optionSpec{name: "layout-only", help: "Create only the saved layout and plain shells"},
		optionSpec{name: "fresh", help: "Start each built-in member in a new conversation"},
	)
	show := command.child("show")
	show.options = []string{"socket", "host"}
	show.operands = []operandSpec{optional("snapshot")}
	list := command.child("ls")
	list.aliases = []string{"list"}
	list.options = []string{"socket", "host"}
	for _, name := range []string{"save", "rm"} {
		cmd := command.child(name)
		cmd.options = []string{"socket", "host"}
		cmd.operands = []operandSpec{required("name")}
	}
	// Native value names (grammar/workspace.rs socket(), host(), --expect).
	for _, name := range []string{"show", "restore", "save", "ls", "rm"} {
		command.child(name).valueNames = map[string]string{"socket": "PATH", "host": "HOST"}
	}
	restore.valueNames["expect"] = "DIGEST"
}

type workspaceInventory struct {
	Version      int                       `json:"version"`
	Host         string                    `json:"host"`
	Socket       string                    `json:"socket,omitempty"`
	Snapshots    []workspace.SnapshotEntry `json:"snapshots"`
	SocketStores []string                  `json:"socketStores,omitempty"`
	unsavedMembers
}

func (r workspaceInventory) JSON() any                  { return r }
func (r workspaceInventory) HumanStream() output.Stream { return output.Stdout }
func (r workspaceInventory) ExitStatus() int            { return 0 }
func (r workspaceInventory) Human(w io.Writer) error {
	var lines strings.Builder
	if len(r.SocketStores) != 0 {
		_, err := fmt.Fprintf(w, "No built-in member snapshots. tmux workspace snapshots exist; select one with %s workspace ls --socket %s.\n%s",
			flavor.Binary, core.CommandWord(r.SocketStores[0]), r.unsavedMembers.text())
		return err
	}
	label, nouns := "Built-in member snapshots:", "members"
	if r.Host == "tmux" {
		label, nouns = fmt.Sprintf("Workspace snapshots on %s:", r.Socket), "panes"
	}
	fmt.Fprintln(&lines, label)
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
		fmt.Fprintf(&lines, "  %s (captured %s; %d %s, %d agents%s)\n", label,
			clistyle.RelativeTime(age), entry.Panes, nouns, entry.Agents, note)
	}
	_, err := io.WriteString(w, lines.String()+r.unsavedMembers.text())
	return err
}

func runWorkspaceInventory(ctx context.Context, root home.Root, inv invocation, builtin, implicit bool) output.Report {
	socket := inv.options["socket"]
	if builtin {
		entries, err := workspace.InventoryBuiltin(root)
		if err != nil {
			return workspaceSnapshotFailure(err, "WORKSPACE_LIST_UNAVAILABLE", false)
		}
		report := workspaceInventory{Version: 1, Host: "pty", Snapshots: entries, unsavedMembers: readUnsaved(ctx, root)}
		if implicit && len(entries) == 0 {
			report.SocketStores = workspace.RecordedSockets(root)
		}
		return report
	}
	if !filepath.IsAbs(socket) || strings.ContainsRune(socket, '\x00') {
		return bindingFailure("USAGE_ERROR", "--socket requires an absolute tmux socket path.", 1)
	}
	entries, err := workspace.Inventory(root, socket)
	if err != nil {
		return workspaceSnapshotFailure(err, "WORKSPACE_LIST_UNAVAILABLE", false)
	}
	return workspaceInventory{Version: 1, Host: "tmux", Socket: socket, Snapshots: entries, unsavedMembers: readUnsaved(ctx, root)}
}
