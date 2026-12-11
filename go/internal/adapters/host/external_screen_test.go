//go:build darwin || linux

package host

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestExternalPaneScreenUsesExactSnapshotAndNoHistory(t *testing.T) {
	root, entry := fixtureDriverApproval(t)
	var capabilities driverprotocol.Capabilities
	if err := json.Unmarshal(entry.Capabilities, &capabilities); err != nil {
		t.Fatal(err)
	}
	capabilities.Ops = append(capabilities.Ops, "capture")
	var err error
	entry.Capabilities, err = json.Marshal(capabilities)
	if err != nil {
		t.Fatal(err)
	}
	writeFixtureApproval(t, root, entry)
	identity := core.Identity{ID: "9cb70dcb-d0ec-45aa-af4c-333177c98940", Name: "Worker", CanonicalName: "worker"}
	start := "ps-v1:Sat Jan 1 00:00:02 2000"
	binding := core.Binding{IdentityID: identity.ID, ID: "c094d147-ccf4-40df-b8b6-32a0d28a9aee",
		Server: fixtureFocusServer(), PaneID: "fixture_2", PanePID: 203, PaneIncarnation: &start}
	marker := &driverprotocol.Marker{IdentityID: string(identity.ID), Name: string(identity.Name),
		CanonicalName: identity.CanonicalName, BindingID: string(binding.ID),
		ServerID: binding.Server.ID, PanePID: binding.PanePID}
	observer := focusDriverFixture{t: t, entry: entry}
	var calls []string
	var ownMarker = marker
	runner := externalRunner(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		if spec.Path == "/bin/ps" {
			return observer.run(ctx, spec)
		}
		op := fixtureCheckDriverCall(t, spec, entry)
		calls = append(calls, op)
		switch op {
		case "snapshot":
			var req driverprotocol.Request[driverprotocol.SnapshotRequest]
			if err := json.Unmarshal(spec.Stdin, &req); err != nil || req.Body.Socket != binding.Server.Socket ||
				req.Body.Panes == nil || !slices.Equal(*req.Body.Panes, []string{binding.PaneID}) {
				t.Fatalf("screen snapshot = %s, %v", spec.Stdin, err)
			}
			return fixtureHostAnswer(t, driverprotocol.SnapshotResponse{Panes: []driverprotocol.Pane{{
				ID: binding.PaneID, PanePID: binding.PanePID, Marker: ownMarker, Cwd: new("/fixture/project"),
			}}}), nil
		case "capture":
			var req driverprotocol.Request[driverprotocol.CaptureRequest]
			if err := json.Unmarshal(spec.Stdin, &req); err != nil || req.Body.Socket != binding.Server.Socket ||
				req.Body.PaneID != binding.PaneID || req.Body.Lines != 0 {
				t.Fatalf("screen capture = %s, %v", spec.Stdin, err)
			}
			return fixtureHostAnswer(t, driverprotocol.CaptureResponse{Text: "visible\n"}), nil
		default:
			t.Fatalf("unexpected screen operation %s", op)
			return ports.Bounded{}, nil
		}
	})
	evidence, text, err := ExternalPaneScreen(t.Context(), root, runner, identity, binding)
	if err != nil || evidence != core.BindingActive || text != "visible\n" || !slices.Equal(calls, []string{"snapshot", "capture"}) {
		t.Fatalf("screen = %v, %q, %v; calls %v", evidence, text, err, calls)
	}
	calls = nil
	cwd, inception, err := ObserveExternalCommandDirectory(t.Context(), root, runner, identity, binding)
	if err != nil || cwd != "/fixture/project" || inception != start || !slices.Equal(calls, []string{"snapshot"}) {
		t.Fatalf("exact external cwd = %q, %q, %v; calls %v", cwd, inception, err, calls)
	}
	calls, ownMarker = nil, nil
	evidence, text, err = ExternalPaneScreen(t.Context(), root, runner, identity, binding)
	if err != nil || evidence != core.BindingMarkerMismatch || text != "" || !slices.Equal(calls, []string{"snapshot"}) {
		t.Fatalf("marker mismatch = %v, %q, %v; calls %v", evidence, text, err, calls)
	}
	cwd, inception, err = ObserveExternalCommandDirectory(t.Context(), root, runner, identity, binding)
	if err != nil || cwd != "" || inception != "" {
		t.Fatalf("mismatched external cwd = %q, %q, %v", cwd, inception, err)
	}

}
