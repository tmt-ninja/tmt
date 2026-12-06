package host

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// TestExternalSnapshotOfAnotherServerIsEvidence is native
// host/external/session.rs snapshot: when the recorded server's process is
// no longer the incarnation the command resolved, the observation is
// HostError::Evidence, whose Display names the driver and the reason.
func TestExternalSnapshotOfAnotherServerIsEvidence(t *testing.T) {
	root, entry := fixtureDriverApproval(t)
	runner := externalRunner(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		// Core observes process starts itself; only the driver is faked.
		if spec.Path == "/bin/ps" {
			return process.Runner{}.Run(ctx, spec)
		}
		if op := fixtureCheckDriverCall(t, spec, entry); op != "snapshot" {
			t.Fatalf("unexpected driver call %s", op)
		}
		return fixtureHostAnswer(t, driverprotocol.SnapshotResponse{Panes: []driverprotocol.Pane{
			{ID: "fixture_1", PanePID: uint64(os.Getpid()), Command: "sh"},
		}}), nil
	})
	binding := core.Binding{PaneID: "fixture_1", Server: core.ServerEvidence{Host: "fixture",
		ID: "11111111-1111-4111-8111-111111111111", Socket: discoverySocket, PID: uint64(os.Getpid()),
		StartTime: "ps-v1:Mon Jan 1 00:00:00 2001"}}
	_, err := ProbeExternalBinding(t.Context(), root, runner, binding)
	var failure *DriverFailure
	if !errors.As(err, &failure) || failure.Kind != DriverEvidence || !errors.Is(err, ErrExternalFocusChanged) ||
		failure.HostText() != "Host driver fixture: the server is no longer the one this command resolved." {
		t.Fatalf("replaced server = %v", err)
	}
}
