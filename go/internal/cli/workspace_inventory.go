package cli

import (
	"cmp"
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
	restore.options = []string{"socket", "host", "expect", "layout-only", "fresh", "plan"}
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
	Damaged      []workspace.DamagedFile   `json:"damaged,omitempty"`
	unsavedMembers
	storeHost string // of the first of SocketStores
}

func (r workspaceInventory) JSON() any                  { return r }
func (r workspaceInventory) HumanStream() output.Stream { return output.Stdout }
func (r workspaceInventory) ExitStatus() int            { return 0 }
func (r workspaceInventory) Human(w io.Writer) error {
	var lines strings.Builder
	if len(r.SocketStores) != 0 {
		_, err := fmt.Fprintf(w, "No built-in member snapshots. %s workspace snapshots exist; select one with %s workspace ls --socket %s.\n%s%s",
			r.storeHost, flavor.Binary, core.CommandWord(r.SocketStores[0]), damagedFilesText(r.Damaged), r.unsavedMembers.text())
		return err
	}
	label, nouns := "Built-in member snapshots:", "members"
	if r.Host != "pty" {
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
	_, err := io.WriteString(w, lines.String()+damagedFilesText(r.Damaged)+r.unsavedMembers.text())
	return err
}

// damagedFilesText names what a restore cannot use. Nothing waits for a person:
// later saves and restores go on with the other files.
func damagedFilesText(files []workspace.DamagedFile) string {
	if len(files) == 0 {
		return ""
	}
	var text strings.Builder
	text.WriteString("Damaged files. Saves and restores go on without them; " + flavor.Binary + " never deletes one that it cannot read:\n")
	for _, file := range files {
		what := file.Problem
		if file.CapturedAtMs != nil {
			what += fmt.Sprintf("; saved %s with %s", savedAge(*file.CapturedAtMs), counted(int(*file.Agents), "agent", "agents"))
		}
		fmt.Fprintf(&text, "  %s (%s)\n", clistyle.Escape(file.File), what)
	}
	return text.String()
}

// storeFailure names the damaged files of a store that gives no saved workspace.
func storeFailure(root home.Root, host, socket string, err error, code string) *output.Failure {
	failure := workspaceSnapshotFailure(err, code, false)
	var names []string
	for _, file := range workspace.DamagedFiles(root, host, socket) {
		names = append(names, file.File+" ("+file.Problem+")")
	}
	if len(names) != 0 {
		failure.Message = strings.TrimRight(failure.Message, ".") + ". Damaged: " + strings.Join(names, ", ")
	}
	return failure
}

func runWorkspaceInventory(ctx context.Context, root home.Root, inv invocation, builtin, implicit bool) output.Report {
	server := inv.server()
	socket := server.Socket
	if builtin {
		entries, err := workspace.InventoryBuiltin(root)
		if err != nil {
			return storeFailure(root, "pty", "", err, "WORKSPACE_LIST_UNAVAILABLE")
		}
		report := workspaceInventory{Version: 1, Host: "pty", Snapshots: entries, Damaged: workspace.DamagedFiles(root, "pty", ""), unsavedMembers: readUnsaved(ctx, root)}
		if implicit && len(entries) == 0 {
			for _, saved := range workspace.AllServers(root) {
				report.SocketStores = append(report.SocketStores, saved.Socket)
				report.storeHost = cmp.Or(report.storeHost, saved.Host)
			}
		}
		return report
	}
	if !filepath.IsAbs(socket) || strings.ContainsRune(socket, '\x00') {
		return bindingFailure("USAGE_ERROR", "--socket requires the absolute path of a terminal server's socket.", 1)
	}
	entries, err := workspace.Inventory(root, server.Address())
	if err != nil {
		return storeFailure(root, server.Host, socket, err, "WORKSPACE_LIST_UNAVAILABLE")
	}
	return workspaceInventory{Version: 1, Host: server.Host, Socket: socket, Snapshots: entries, Damaged: workspace.DamagedFiles(root, server.Host, socket), unsavedMembers: readUnsaved(ctx, root)}
}
