//go:build darwin || linux

package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/agy"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type agyDigestSnapshotFixture struct {
	ports.Store
	ports.StoreTx
	ports.BindingRepo
	binding  *core.Binding
	resume   *core.ResumeSnapshot
	endpoint core.EndpointKey
	inRead   bool
	reads    int
	queries  []string
	closeErr error
}

func (f *agyDigestSnapshotFixture) Read(_ context.Context, fn func(ports.StoreTx) error) error {
	f.reads++
	f.inRead = true
	err := fn(f)
	f.inRead = false
	return errors.Join(err, f.closeErr)
}

func (f *agyDigestSnapshotFixture) Bindings() ports.BindingRepo { return f }

func (f *agyDigestSnapshotFixture) FindByEndpoint(key core.EndpointKey) (*core.Binding, error) {
	if !f.inRead || key != f.endpoint {
		return nil, errors.New("unexpected endpoint lookup")
	}
	f.queries = append(f.queries, "endpoint")
	return f.binding, nil
}

func (f *agyDigestSnapshotFixture) ReadResume(id core.IdentityID) (*core.ResumeSnapshot, error) {
	if !f.inRead || f.binding == nil || id != f.binding.IdentityID {
		return nil, errors.New("unexpected remembered-session lookup")
	}
	f.queries = append(f.queries, "resume")
	return f.resume, nil
}

func TestAgyDigestAdmissionUsesOneExactReadBeforeProcessProof(t *testing.T) {
	const session = "exact-session"
	const panePID, runtimePID, ownerPID = 90000001, 90000002, 90000003
	const start = "Mon Jan 1 00:00:00 2024"
	const token = "ps-v1:" + start
	identity := core.Identity{ID: "identity", Name: "Worker", CanonicalName: "worker"}
	main := core.ProcessIncarnation{PID: runtimePID, StartIdentity: token}
	owner := core.ProcessIncarnation{PID: ownerPID, StartIdentity: token}
	binding := core.Binding{
		ID: "binding", IdentityID: identity.ID, PaneID: "%3", PanePID: panePID, PaneIncarnation: new(token),
		Server:  core.ServerEvidence{Host: "tmux", ID: "server", Socket: "/tmp/fixture.sock", PID: 90000004, StartTime: token},
		Session: core.BindingSessionState{RuntimeState: "running", Runtime: &main, LaunchOwner: &owner, ProviderSessionID: new(session)},
	}
	marker := binding.Marker(identity)
	probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: binding.Server,
		Panes: []core.PaneObservation{{ID: binding.PaneID, PID: panePID, Incarnation: new(token), Marker: &marker}}}
	launch := core.HookCaptureLaunch{IdentityID: identity.ID, BindingID: binding.ID, OwnerPID: ownerPID, OwnerStart: token}
	for _, tc := range []struct {
		name        string
		mutate      func(*agyDigestSnapshotFixture, *core.HookCaptureLaunch)
		wantQueries []string
		wantProof   bool
	}{
		{name: "exact", wantQueries: []string{"endpoint", "resume"}, wantProof: true},
		{name: "missing endpoint", mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) { f.binding = nil },
			wantQueries: []string{"endpoint"}},
		{name: "endpoint row moved", mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) { f.binding.PaneID = "%4" },
			wantQueries: []string{"endpoint"}},
		{name: "remembered binding differs", mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
			f.resume.PriorBinding.Session.Runtime = &core.ProcessIncarnation{PID: runtimePID, StartIdentity: "old"}
		}, wantQueries: []string{"endpoint", "resume"}},
		{name: "different remembered driver", mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
			f.resume.Selected.Driver = core.DriverCodex
		}, wantQueries: []string{"endpoint", "resume"}},
		{name: "different remembered session", mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
			f.resume.Selected.ProviderSession = "old"
		}, wantQueries: []string{"endpoint", "resume"}},
		{name: "missing remembered selection", mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
			f.resume.Selected = nil
		}, wantQueries: []string{"endpoint", "resume"}},
		{name: "different supplied owner", mutate: func(_ *agyDigestSnapshotFixture, scope *core.HookCaptureLaunch) {
			scope.OwnerStart = "old"
		}, wantQueries: []string{"endpoint", "resume"}},
		{name: "failed snapshot close", mutate: func(f *agyDigestSnapshotFixture, _ *core.HookCaptureLaunch) {
			f.closeErr = errors.New("fixture snapshot close failed")
		}, wantQueries: []string{"endpoint", "resume"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current, byIdentity, scope := binding, binding, launch
			// Distinct allocated fields from the two reads must compare by value.
			byIdentity.Session.Runtime, byIdentity.Session.LaunchOwner = new(main), new(owner)
			f := &agyDigestSnapshotFixture{binding: &current, endpoint: binding.EndpointKey(),
				resume: &core.ResumeSnapshot{Identity: identity, PriorBinding: &byIdentity,
					Selected: &core.ResumeSession{Driver: "agy", ProviderSession: session}}}
			if tc.mutate != nil {
				tc.mutate(f, &scope)
			}
			queries := 0
			runner := digestWorkerRun(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				if f.inRead || !tc.wantProof {
					t.Fatalf("host proof ran inside a read or after refused storage: %v", spec.Args)
				}
				queries++
				if slices.Equal(spec.Args, []string{"-A", "-o", "pid=,ppid=,comm="}) {
					return ports.Bounded{Stdout: fmt.Appendf(nil, "%d %d tmt-go\n%d %d agy\n%d 1 sh\n",
						os.Getpid(), runtimePID, runtimePID, panePID, panePID)}, nil
				}
				if len(spec.Args) == 6 && (queries == 2 && spec.Args[1] == fmt.Sprint(runtimePID) ||
					queries == 3 && spec.Args[1] == fmt.Sprint(ownerPID)) {
					return ports.Bounded{Stdout: []byte(start + " S\n")}, nil
				}
				t.Fatalf("unexpected process probe %v", spec.Args)
				return ports.Bounded{}, nil
			})
			got, err := proveAgyDigestLaunch(t.Context(), f, f.endpoint, probe, session, &scope, runner)
			if !errors.Is(err, f.closeErr) || f.reads != 1 || !slices.Equal(f.queries, tc.wantQueries) ||
				(got != nil) != tc.wantProof {
				t.Fatalf("admission = %+v, %v, snapshots = %d, queries = %v", got, err, f.reads, f.queries)
			}
			if tc.wantProof && (queries != 3 || got.launch != launch || got.runtime != main || !reflect.DeepEqual(got.binding, binding)) {
				t.Fatalf("proved evidence = %+v after %d queries", got, queries)
			}
		})
	}
}

func TestAgyStopCapturePreparationUsesExactProvedLaunch(t *testing.T) {
	const token = "ps-v1:Mon Jan 1 00:00:00 2024"
	const session = "exact-session"
	const observedAt = 77
	owner := core.ProcessIncarnation{PID: 41, StartIdentity: token}
	main := core.ProcessIncarnation{PID: 42, StartIdentity: token}
	binding := core.Binding{ID: "binding", IdentityID: "identity", Session: core.BindingSessionState{
		RuntimeState: "running", Runtime: &main, LaunchOwner: &owner, ProviderSessionID: new(session),
	}}
	proved := agyDigestLaunchEvidence{binding: binding, runtime: main, launch: core.HookCaptureLaunch{
		IdentityID: binding.IdentityID, BindingID: binding.ID, OwnerPID: owner.PID, OwnerStart: owner.StartIdentity,
	}}
	stop, ok := agy.DecodeStopCapture([]byte(`{"conversationId":"exact-session","fullyIdle":true,"finalModelOutput":"Done!","transcriptPath":"must-not-open"}`))
	if !ok {
		t.Fatal("invalid private Stop fixture")
	}
	for _, tc := range []struct {
		name   string
		update func(*agyDigestLaunchEvidence, *agy.StopCapture)
		want   bool
	}{
		{name: "exact", want: true},
		{name: "continued", update: func(_ *agyDigestLaunchEvidence, s *agy.StopCapture) { s.Continuation = true }, want: true},
		{name: "interrupted drops final", update: func(_ *agyDigestLaunchEvidence, s *agy.StopCapture) { s.Interrupted = true }, want: true},
		{name: "wrong session", update: func(_ *agyDigestLaunchEvidence, s *agy.StopCapture) { s.Session = "other" }},
		{name: "wrong identity", update: func(e *agyDigestLaunchEvidence, _ *agy.StopCapture) { e.launch.IdentityID = "other" }},
		{name: "wrong binding", update: func(e *agyDigestLaunchEvidence, _ *agy.StopCapture) { e.launch.BindingID = "other" }},
		{name: "wrong owner start", update: func(e *agyDigestLaunchEvidence, _ *agy.StopCapture) { e.launch.OwnerStart = "old" }},
		{name: "wrong runtime", update: func(e *agyDigestLaunchEvidence, _ *agy.StopCapture) { e.runtime.PID++ }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			evidence, decoded := proved, stop
			if tc.update != nil {
				tc.update(&evidence, &decoded)
			}
			event := &core.HookCaptureEvent{ID: "prepared-event"}
			store := &hookCaptureFixture{event: event}
			got, err := prepareAgyStopCapture(t.Context(), store, &evidence, decoded, observedAt)
			if !tc.want {
				if err != nil || got != nil || store.input.Expected.ID != "" || store.commit != nil {
					t.Fatalf("refused preparation = %+v, %v, store = %+v", got, err, store)
				}
				return
			}
			want := ports.HookCapturePreparation{Expected: binding, Owner: owner, Runtime: main, Driver: "agy",
				ProviderSession: session, Final: stop.Final, ObservedAtMs: observedAt,
				Interrupted: decoded.Interrupted, Continuation: decoded.Continuation}
			if decoded.Interrupted {
				want.Final = nil
			}
			if err != nil || got != event || !reflect.DeepEqual(store.input, want) || store.commit != nil {
				t.Fatalf("preparation = %+v, %v, input = %+v, want %+v", got, err, store.input, want)
			}
		})
	}
}
