package workspace

import (
	"context"
	"encoding/base64"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	// A rename that did not rewrite the marker loses nobody: IDs own a pane.
	marker.Name, marker.CanonicalName = "OldOwner", "oldowner"
	if got := snapshotIdentity(server, observation, process, records); got == nil || got.Name != "Owner" || got.Unverified != nil {
		t.Fatalf("a renamed member lost its pane: %+v", got)
	}
	marker = binding.Marker(identity)
	marker.IdentityID = "somebody-else"
	if snapshotIdentity(server, observation, process, records) != nil {
		t.Fatal("a marker of another identity acquired this one")
	}
	marker = binding.Marker(identity)
	server.Socket += "-other"
	if snapshotIdentity(server, observation, process, records) != nil {
		t.Fatal("annotation crossed the recorded server boundary")
	}
}

// A pane that cannot prove its recorded member still names it, marked; a pane
// that belongs to somebody else never does.
func TestWorkspaceCaptureNeverSavesARecordedMemberAsAnEmptyPane(t *testing.T) {
	start, other := "pane-start", "other-start"
	server := core.ServerEvidence{Host: "tmux", ID: "marked", Socket: "/private/socket", PID: 10, StartTime: "200"}
	identity := core.Identity{ID: "owner", Name: "Owner", CanonicalName: "owner", Lifetime: core.LifetimeSaved}
	session := core.ResumeSession{Driver: "codex", Mode: "embedded", ProviderSession: "conversation"}
	for _, test := range []struct {
		name   string
		change func(server *core.ServerEvidence, pane *core.PaneObservation, process *runtime.Incarnation, binding *core.Binding)
		want   string
	}{
		{"marker gone", func(_ *core.ServerEvidence, pane *core.PaneObservation, _ *runtime.Incarnation, _ *core.Binding) {
			pane.Marker = nil
		}, "pane_marker"},
		{"marker of another TMT store", func(_ *core.ServerEvidence, pane *core.PaneObservation, _ *runtime.Incarnation, _ *core.Binding) {
			pane.Marker.BindingID, pane.Marker.IdentityID = "foreign", "stranger"
		}, "pane_marker"},
		{"process start not read", func(_ *core.ServerEvidence, _ *core.PaneObservation, process *runtime.Incarnation, _ *core.Binding) {
			*process = runtime.Incarnation{}
		}, "pane_start"},
		{"process start never recorded", func(_ *core.ServerEvidence, _ *core.PaneObservation, _ *runtime.Incarnation, binding *core.Binding) {
			binding.PaneIncarnation = nil
		}, "pane_start"},
		{"marker of another member here", func(_ *core.ServerEvidence, pane *core.PaneObservation, _ *runtime.Incarnation, _ *core.Binding) {
			pane.Marker.BindingID, pane.Marker.IdentityID = "second", "second-owner"
		}, ""},
		{"another process in the pane", func(_ *core.ServerEvidence, pane *core.PaneObservation, _ *runtime.Incarnation, _ *core.Binding) {
			pane.PID, pane.Marker = 12, nil
		}, ""},
		{"the PID used again", func(_ *core.ServerEvidence, pane *core.PaneObservation, process *runtime.Incarnation, _ *core.Binding) {
			process.Start, pane.Marker = other, nil
		}, ""},
		{"a new server with the same pane ID", func(server *core.ServerEvidence, pane *core.PaneObservation, _ *runtime.Incarnation, _ *core.Binding) {
			server.PID, server.StartTime, pane.Marker = 20, "300", nil
		}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			binding := core.Binding{ID: "binding", IdentityID: identity.ID, Server: server, PaneID: "%0", PanePID: 11, PaneIncarnation: &start}
			marker := binding.Marker(identity)
			live, pane, process := server, core.PaneObservation{ID: "%0", PID: 11, Marker: &marker}, runtime.Incarnation{PID: 11, Start: start}
			test.change(&live, &pane, &process, &binding)
			record := storage.WorkspaceIdentity{Identity: identity, Binding: &binding, Remembered: &session}
			bindings := map[core.BindingID]storage.WorkspaceIdentity{binding.ID: record, "second": {}}
			if got := snapshotIdentity(live, pane, process, bindings); got != nil {
				t.Fatalf("proved without evidence: %+v", got)
			}
			got := unverifiedIdentity(live, pane, process, record, bindings)
			if test.want == "" {
				if got != nil {
					t.Fatalf("named a member in somebody else's pane: %+v", got)
				}
				return
			}
			if got == nil || got.ID != "owner" || got.Session == nil || *got.Session != "conversation" ||
				got.Unverified == nil || *got.Unverified != test.want {
				t.Fatalf("saved %+v, want the member marked %s", got, test.want)
			}
		})
	}
}

// The old server's member and the new server's member can both be recorded in
// pane %5 of one socket; whichever row comes last must not hide the live one.
func TestWorkspaceCaptureLooksOnlyAtTheMembersOfThisServer(t *testing.T) {
	server := core.ServerEvidence{Host: "tmux", ID: "new", Socket: "/private/socket", PID: 20, StartTime: "300"}
	old := server
	old.ID, old.PID, old.StartTime = "old", 10, "200"
	row := func(id core.IdentityID, server core.ServerEvidence, pid uint64) storage.WorkspaceIdentity {
		return storage.WorkspaceIdentity{Identity: core.Identity{ID: id, Name: core.Name(id), Lifetime: core.LifetimeSaved},
			Binding: &core.Binding{ID: core.BindingID("binding-" + id), IdentityID: id, Server: server, PaneID: "%5", PanePID: pid}}
	}
	live, stale := row("live", server, 21), row("stale", old, 11)
	for name, rows := range map[string][]storage.WorkspaceIdentity{"stale last": {live, stale}, "stale first": {stale, live}} {
		t.Run(name, func(t *testing.T) {
			got := unverifiedIdentity(server, core.PaneObservation{ID: "%5", PID: 21}, runtime.Incarnation{PID: 21, Start: "s"},
				recordedPanes(server, rows)["%5"], nil)
			if got == nil || got.ID != "live" || got.Unverified == nil {
				t.Fatalf("saved %+v, want the live member", got)
			}
		})
	}
	if panes := recordedPanes(server, []storage.WorkspaceIdentity{stale}); len(panes) != 0 {
		t.Fatalf("a member of the old server was found in the new one: %+v", panes)
	}
}

// Native tmux workspace_capture admits saved argv only while its recorded
// process is the exact live foreground in the pane carrying the marker.
func TestWorkspaceCaptureRequiresExactForegroundCommandMarker(t *testing.T) {
	// No account shell startup files or deferred history writes in a pane
	// that exists only to supply a reproducible foreground process.
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("ENV", "")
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
	var ownerPID, otherPID int
	for _, row := range topology.Rows {
		switch row.Pane.ID {
		case first:
			ownerPID = int(row.Pane.PID)
		case other:
			otherPID = int(row.Pane.PID)
		}
	}
	serverPID := int(topology.Server.PID)
	observer := runtime.Observer{Process: client.Process}
	starts, err := observer.ObserveStarts(t.Context(), []int{serverPID, ownerPID, otherPID})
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
	for _, pane := range []string{other, first} {
		server.Run("send-keys", "-t", pane, "-l", "exit")
		server.Run("send-keys", "-t", pane, "Enter")
	}
	// tmux command completion only confirms the keystroke. Both shell
	// incarnations must be gone before TestMain removes the fixture HOME.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for _, pid := range []int{ownerPID, otherPID} {
		expected := starts[pid]
		if !expected.Valid() {
			t.Fatalf("cannot pin fixture shell %d", pid)
		}
		for {
			observed, err := observer.Observe(ctx, pid)
			if err != nil {
				t.Fatal(err)
			}
			if observed.Match(expected) == runtime.Gone {
				break
			}
			select {
			case <-ctx.Done():
				t.Fatalf("fixture shell %d did not exit: %v", pid, ctx.Err())
			case <-ticker.C:
			}
		}
	}
}

// Only the binding for this one run of the server names a pane that was saved
// without a name, and two members for one pane name nobody.
func TestMembersOfServerNeedTheSameServerAndPane(t *testing.T) {
	id := "server"
	server := SnapshotServer{Socket: "/tmp/s", ID: &id, Process: core.ProcessIncarnation{PID: 7}}
	row := func(name, pane string, change func(*core.Binding)) storage.WorkspaceIdentity {
		binding := core.Binding{IdentityID: core.IdentityID(name), PaneID: pane,
			Server: core.ServerEvidence{Host: "tmux", ID: id, Socket: "/tmp/s", PID: 7}}
		if change != nil {
			change(&binding)
		}
		return storage.WorkspaceIdentity{Identity: core.Identity{ID: core.IdentityID(name)}, Binding: &binding}
	}
	got := membersOfServer(server, []storage.WorkspaceIdentity{
		row("here", "%1", nil), row("one", "%2", nil), row("two", "%2", nil),
		row("restarted", "%3", func(b *core.Binding) { b.Server.ID = "other" }),
		row("process", "%4", func(b *core.Binding) { b.Server.PID = 8 }),
		row("socket", "%5", func(b *core.Binding) { b.Server.Socket = "/tmp/o" }),
		row("host", "%6", func(b *core.Binding) { b.Server.Host = "pty" }),
		{Identity: core.Identity{ID: "unbound"}},
	})
	if len(got) != 2 || len(got["%1"]) != 1 || len(got["%2"]) != 2 {
		t.Fatalf("members by pane = %+v", got)
	}
}
