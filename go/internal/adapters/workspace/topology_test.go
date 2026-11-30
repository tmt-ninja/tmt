package workspace

import (
	"encoding/base64"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestWorkspaceCaptureAnnotatesOnlyExactRecordedBinding(t *testing.T) {
	start := "live-pane-incarnation"
	server := core.ServerEvidence{Host: "tmux", ID: "marked", Socket: "/private/socket", PID: 10, StartTime: "200"}
	identity := core.Identity{ID: "owner", Name: "Owner", CanonicalName: "owner", Lifetime: core.LifetimeSaved}
	binding := core.Binding{
		ID: "binding", IdentityID: identity.ID, Server: server,
		PaneID: "%0", PanePID: 11, PaneIncarnation: &start,
	}
	driver := core.DriverName("codex")
	channel := false
	records := map[core.BindingID]storage.WorkspaceIdentity{
		binding.ID: {Identity: identity, Binding: &binding, PreferredDriver: &driver, Channel: &channel},
	}
	marker := binding.Marker(identity)
	observation := core.PaneObservation{ID: binding.PaneID, PID: binding.PanePID, Marker: &marker}
	process := runtime.Incarnation{PID: int(binding.PanePID), Start: start}
	got := snapshotIdentity(server, observation, process, records)
	if got == nil || got.Name != "Owner" || got.Harness == nil || *got.Harness != "codex" ||
		got.Session != nil || got.Channel == nil || *got.Channel {
		t.Fatalf("lost exact annotation: %+v", got)
	}
	process.Start = "reused-pid"
	if snapshotIdentity(server, observation, process, records) != nil {
		t.Fatal("pane PID without its exact incarnation acquired identity")
	}
	process.Start = start
	marker.Name = "OldOwner"
	if snapshotIdentity(server, observation, process, records) != nil {
		t.Fatal("stale binding marker acquired identity")
	}
	marker.Name = identity.Name
	server.Socket += "-other"
	if snapshotIdentity(server, observation, process, records) != nil {
		t.Fatal("annotation crossed the recorded server boundary")
	}
}

// Native tmux workspace_capture admits saved argv only while its recorded
// process is the exact live foreground in the pane carrying the marker.
func TestWorkspaceCaptureRequiresExactForegroundCommandMarker(t *testing.T) {
	server := tmuxtest.Start(t)
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	client := tmux.Client{Path: path, Process: process.Runner{}}
	first := strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
	other := strings.TrimSpace(server.Run("new-window", "-d", "-t", "=t:", "-P", "-F", "#{pane_id}"))
	topology, err := client.WorkspaceTopology(t.Context(), server.Socket)
	if err != nil {
		t.Fatal(err)
	}
	var ownerPID int
	for _, row := range topology.Rows {
		if row.Pane.ID == first {
			ownerPID = int(row.Pane.PID)
		}
	}
	serverPID := int(topology.Server.PID)
	observer := runtime.Observer{Process: client.Process}
	starts, err := observer.ObserveStarts(t.Context(), []int{serverPID, ownerPID})
	if err != nil {
		t.Fatal(err)
	}
	expected := SnapshotServer{Socket: server.Socket, Process: core.ProcessIncarnation{PID: uint64(serverPID), StartIdentity: starts[serverPID].Start}}
	command := SnapshotCommand{Argv: []string{"tmt", "fixture", "literal value"}, Owner: core.ProcessIncarnation{PID: uint64(ownerPID), StartIdentity: starts[ownerPID].Start}}
	marker := func(command SnapshotCommand) string {
		t.Helper()
		body, err := command.MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		return base64.RawURLEncoding.EncodeToString(body)
	}
	dir := t.TempDir()
	root := home.Root{Dir: dir, Database: filepath.Join(dir, home.DatabaseName)}
	check := func(want bool) {
		t.Helper()
		snapshot, err := ObserveSnapshot(t.Context(), root, expected, client)
		if err != nil {
			t.Fatal(err)
		}
		if len(snapshot.Panes) != 2 {
			t.Fatalf("unexpected panes: %+v", snapshot.Panes)
		}
		for _, pane := range snapshot.Panes {
			if (pane.Command != nil) != (want && pane.ID == first) {
				t.Fatalf("unexpected marker in pane %s: %+v", pane.ID, pane.Command)
			}
			if pane.Command != nil && (pane.Command.Owner != command.Owner || strings.Join(pane.Command.Argv, "|") != "tmt|fixture|literal value") {
				t.Fatalf("decoded marker: %+v", pane.Command)
			}
		}
	}
	server.Run("set-option", "-p", "-t", first, flavor.OptionNamespace+"workspace-command", marker(command))
	server.Run("set-option", "-p", "-t", other, flavor.OptionNamespace+"workspace-command", marker(command))
	check(true)
	stale := command
	stale.Owner.StartIdentity += "-stale"
	replacement := marker(stale)
	pane := ports.PaneRef{Server: server.Socket, PaneID: first}
	if err := client.SetWorkspaceCommand(t.Context(), pane, replacement); err != nil {
		t.Fatal(err)
	}
	if err := client.ClearWorkspaceCommand(t.Context(), pane, marker(command)); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(server.Run("show-options", "-pqv", "-t", first, flavor.OptionNamespace+"workspace-command")); got != replacement {
		t.Fatalf("clearing old marker changed its replacement: %q", got)
	}
	check(false)
	server.Run("set-option", "-p", "-t", first, flavor.OptionNamespace+"workspace-command", "not a marker")
	check(false)
}
