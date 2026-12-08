package host

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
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

// TestExternalProbeOfAnEmptySnapshotNeedsTheServersStart is native
// ExternalDriver::probe (host/external/session.rs :611-646) for a scoped
// snapshot the driver answers without the pane. It is Live, and so the loss
// of that pane, only on the recorded server process; while that process
// cannot be observed the probe is unknown, and a process that is gone or
// another incarnation is Dead. Talk queues a request offline on this
// answer, so an unverified start must never read as a loss.
func TestExternalProbeOfAnEmptySnapshotNeedsTheServersStart(t *testing.T) {
	observed, err := (runtime.Observer{Process: process.Runner{}}).Observe(t.Context(), os.Getpid())
	own := observed.Incarnation
	if err != nil || !own.Valid() {
		t.Fatalf("own start: %+v, %v", observed, err)
	}
	for _, tc := range []struct {
		name   string
		start  string
		ps     error
		want   core.EndpointProbeState
		driver int
	}{
		{name: "the recorded server answers", start: own.Start, want: core.EndpointProbeLive, driver: 1},
		{name: "the server start cannot be read", start: own.Start, ps: errors.New("fixture ps"), want: core.EndpointProbeUnknown},
		{name: "another process holds the pid", start: "ps-v1:Mon Jan 1 00:00:00 2001", want: core.EndpointProbeDead},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, entry := fixtureDriverApproval(t)
			calls := 0
			runner := externalRunner(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				if spec.Path == "/bin/ps" {
					if tc.ps != nil {
						return ports.Bounded{}, tc.ps
					}
					return process.Runner{}.Run(ctx, spec)
				}
				if op := fixtureCheckDriverCall(t, spec, entry); op != "snapshot" {
					t.Fatalf("unexpected driver call %s", op)
				}
				calls++
				return fixtureHostAnswer(t, driverprotocol.SnapshotResponse{Panes: []driverprotocol.Pane{}}), nil
			})
			server := core.ServerEvidence{Host: "fixture", ID: "11111111-1111-4111-8111-111111111111", Socket: discoverySocket,
				PID: uint64(os.Getpid()), StartTime: tc.start}
			probe, _, err := ProbeExternalServer(t.Context(), root, runner, server, []string{"fixture_1"})
			if err != nil || probe.State != tc.want || len(probe.Panes) != 0 || calls != tc.driver {
				t.Fatalf("probe = %+v, %v, driver calls %d; want state %v, %d calls", probe, err, calls, tc.want, tc.driver)
			}
		})
	}
}
