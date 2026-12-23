package host

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// startsReader reads process starts from the kernel, as the production
// process.Runner does. A runner with Run alone makes Core ask /bin/ps within
// one second, so its test depends on how fast this computer starts a process.
type startsReader struct {
	externalRunner
	kernel process.Runner
}

func (r startsReader) NativeProcessStarts(ctx context.Context, pids []int) ([]sys.ProcessStart, bool) {
	return r.kernel.NativeProcessStarts(ctx, pids)
}

// nativeStartsRunner fakes the driver only; a call to ps reaches the driver
// check and fails the test.
func nativeStartsRunner(driver externalRunner) ports.Process {
	return startsReader{externalRunner: driver}
}

// TestExternalSnapshotOfAnotherServerIsEvidence is native
// host/external/session.rs snapshot: when the recorded server's process is
// no longer the incarnation the command resolved, the observation is
// HostError::Evidence, whose Display names the driver and the reason.
func TestExternalSnapshotOfAnotherServerIsEvidence(t *testing.T) {
	root, entry := fixtureDriverApproval(t)
	runner := nativeStartsRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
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
			scripted := externalRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				if spec.Path == "/bin/ps" && tc.ps != nil {
					return ports.Bounded{}, tc.ps
				}
				if op := fixtureCheckDriverCall(t, spec, entry); op != "snapshot" {
					t.Fatalf("unexpected driver call %s", op)
				}
				calls++
				return fixtureHostAnswer(t, driverprotocol.SnapshotResponse{Panes: []driverprotocol.Pane{}}), nil
			})
			var runner ports.Process = nativeStartsRunner(scripted)
			if tc.ps != nil {
				runner = scripted
			}
			server := core.ServerEvidence{Host: "fixture", ID: "11111111-1111-4111-8111-111111111111", Socket: discoverySocket,
				PID: uint64(os.Getpid()), StartTime: tc.start}
			probe, _, err := ProbeExternalServer(t.Context(), root, runner, server, []string{"fixture_1"})
			if err != nil || probe.State != tc.want || len(probe.Panes) != 0 || calls != tc.driver {
				t.Fatalf("probe = %+v, %v, driver calls %d; want state %v, %d calls", probe, err, calls, tc.want, tc.driver)
			}
		})
	}
}

// A pane the driver RETURNED whose process start this machine could not
// sample is still that pane: native keeps the row with no start
// (host/external/session.rs observe :524-534, observation :559-566) and
// core's evaluation decides by its PID and marker (binding/observation.rs
// :61-87). The two readers talk decides and reconciles with must not turn
// it into an empty snapshot, which reads as a lost pane: queued offline, a
// saved binding detached, a temporary identity retired. The control is the
// snapshot that really has no pane.
func TestExternalRecipientReadsKeepAPaneWithNoSampledStart(t *testing.T) {
	observed, err := (runtime.Observer{Process: process.Runner{}}).Observe(t.Context(), os.Getpid())
	if err != nil || !observed.Incarnation.Valid() {
		t.Fatalf("own start: %+v, %v", observed, err)
	}
	// A pid no process holds, proved by the kernel (ESRCH).
	gone := uint64(99990)
	for !sys.ProcessGone(int(gone)) {
		gone--
	}
	identity := core.Identity{ID: "22222222-2222-4222-8222-222222222222", Name: "Worker", CanonicalName: "worker"}
	binding := core.Binding{ID: "33333333-3333-4333-8333-333333333333", IdentityID: identity.ID, PaneID: "fixture_1", PanePID: gone,
		PaneIncarnation: new("ps-v1:Mon Jan 1 00:00:00 2001"),
		Server: core.ServerEvidence{Host: "fixture", ID: "11111111-1111-4111-8111-111111111111", Socket: discoverySocket,
			PID: uint64(os.Getpid()), StartTime: observed.Incarnation.Start}}
	marker := &driverprotocol.Marker{Name: "Worker", CanonicalName: "worker", IdentityID: string(identity.ID),
		BindingID: string(binding.ID), ServerID: binding.Server.ID, PanePID: gone}
	for _, tc := range []struct {
		name  string
		panes []driverprotocol.Pane
		want  core.BindingEvidence
	}{
		{"the pane is returned, its start is not sampled", []driverprotocol.Pane{{ID: "fixture_1", PanePID: gone, Command: "sh", Marker: marker}},
			core.BindingActive},
		{"returned without its marker", []driverprotocol.Pane{{ID: "fixture_1", PanePID: gone, Command: "sh"}}, core.BindingMarkerMismatch},
		{"the snapshot has no pane", []driverprotocol.Pane{}, core.BindingEndpointLost},
	} {
		for _, read := range []struct {
			name string
			run  func(home.Root, ports.Process) (core.EndpointProbe, error)
		}{
			{"status", func(root home.Root, runner ports.Process) (core.EndpointProbe, error) {
				return ProbeExternalRecipient(t.Context(), root, runner, binding)
			}},
			{"resolution", func(root home.Root, runner ports.Process) (core.EndpointProbe, error) {
				return SnapshotExternalBinding(t.Context(), root, runner, binding)
			}},
			// The listing's form also keeps the pane's display row.
			{"listing", func(root home.Root, runner ports.Process) (core.EndpointProbe, error) {
				probe, rows, err := ProbeExternalServerPanes(t.Context(), root, runner, binding.Server, []string{binding.PaneID})
				if err == nil && len(rows) != len(probe.Panes) {
					err = fmt.Errorf("%d display rows for %d panes", len(rows), len(probe.Panes))
				}
				return probe, err
			}},
		} {
			t.Run(tc.name+"/"+read.name, func(t *testing.T) {
				root, entry := fixtureDriverApproval(t)
				runner := nativeStartsRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
					if op := fixtureCheckDriverCall(t, spec, entry); op != "snapshot" {
						t.Fatalf("unexpected driver call %s", op)
					}
					return fixtureHostAnswer(t, driverprotocol.SnapshotResponse{Panes: tc.panes}), nil
				})
				probe, err := read.run(root, runner)
				if err != nil || probe.State != core.EndpointProbeLive || len(probe.Panes) != len(tc.panes) {
					t.Fatalf("probe = %+v, %v; want a live snapshot of %d panes", probe, err, len(tc.panes))
				}
				if len(probe.Panes) == 1 && probe.Panes[0].Incarnation != nil {
					t.Fatalf("a start was invented: %q", *probe.Panes[0].Incarnation)
				}
				if state, _ := core.EvaluateBinding(identity, &binding, probe); state != tc.want {
					t.Fatalf("binding state = %v, want %v", state, tc.want)
				}
			})
		}
	}
}

// The read of the server's and panes' process starts that follows a driver's
// snapshot is the driver's own failure in native: observe maps it with
// driver_process (host/external/session.rs :524-525, :298-306) to
// CallError::Process, "Driver <name>: External command failed: <kind>"
// (driver_protocol/process.rs :56). It must reach its readers as that
// DriverFailure, not as a bare error they answer with a sentence of Go's.
func TestExternalObservationProcessReadFailureIsTheDriversAsNative(t *testing.T) {
	for _, tc := range []struct {
		name string
		ps   error
		want string
	}{
		{"past its deadline", context.DeadlineExceeded, "Driver fixture: External command failed: Timeout"},
		{"over its bound", process.ErrOutputLimit, "Driver fixture: External command failed: OutputLimit"},
		{"not started", process.ErrChildNotStarted, "Driver fixture: External command failed: Spawn"},
		{"cleanup not confirmed", errors.Join(context.DeadlineExceeded, process.ErrChildCleanupUnconfirmed),
			"Driver fixture: External command failed: Timeout (cleanup failed)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, entry := fixtureDriverApproval(t)
			runner := externalRunner(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				if spec.Path == "/bin/ps" {
					return ports.Bounded{}, tc.ps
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
			for name, read := range map[string]func() error{
				"probe":    func() error { _, err := ProbeExternalBinding(t.Context(), root, runner, binding); return err },
				"snapshot": func() error { _, err := SnapshotExternalBinding(t.Context(), root, runner, binding); return err },
			} {
				err := read()
				var failure *DriverFailure
				if !errors.As(err, &failure) || failure.HostText() != tc.want || !errors.Is(err, tc.ps) {
					t.Errorf("%s: %v (%T), want a driver failure %q that keeps its cause", name, err, err, tc.want)
				}
			}
		})
	}
}
