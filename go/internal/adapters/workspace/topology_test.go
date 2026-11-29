package workspace

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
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
