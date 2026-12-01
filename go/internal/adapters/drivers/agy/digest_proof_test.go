//go:build darwin || linux

package agy

import (
	"context"
	"errors"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

type digestProofObserver struct {
	t                     *testing.T
	main                  runtime.Incarnation
	owner                 runtime.Observation
	mainErr, ownerErr     error
	mainCalls, ownerCalls int
	onOwner               func()
}

func (o *digestProofObserver) MainInPane(_ context.Context, caller, pane int, provider string) (runtime.Incarnation, error) {
	o.mainCalls++
	if caller != 45 || pane != 40 || provider != "agy" {
		o.t.Fatalf("unexpected ancestry query: caller %d, pane %d, provider %q", caller, pane, provider)
	}
	return o.main, o.mainErr
}

func (o *digestProofObserver) Observe(_ context.Context, pid int) (runtime.Observation, error) {
	o.ownerCalls++
	if pid != 41 {
		o.t.Fatalf("probed owner PID %d, want 41", pid)
	}
	if o.onOwner != nil {
		o.onOwner()
	}
	return o.owner, o.ownerErr
}

func TestAgyDigestStopProvesExactIndependentLaunch(t *testing.T) {
	const start = "ps-v1:Mon Jan 1 00:00:00 2024"
	const reused = "ps-v1:Mon Jan 1 00:00:01 2024"
	const thread = "exact-thread"
	identity := core.Identity{ID: "identity", Name: "Worker", CanonicalName: "worker"}
	main := core.ProcessIncarnation{PID: 42, StartIdentity: start}
	owner := core.ProcessIncarnation{PID: 41, StartIdentity: start}
	binding := core.Binding{
		ID: "binding", IdentityID: identity.ID, PaneID: "%3", PanePID: 40, PaneIncarnation: new(start),
		Server:  core.ServerEvidence{Host: "tmux", ID: "server", Socket: "/tmp/fixture.sock", PID: 39, StartTime: start},
		Session: core.BindingSessionState{RuntimeState: "running", Runtime: &main, LaunchOwner: &owner, ProviderSessionID: new(thread)},
	}
	for _, tc := range []struct {
		name                  string
		mutate                func(*core.Binding, *core.EndpointProbe, *core.ProcessIncarnation, *digestProofObserver)
		mainCalls, ownerCalls int
		accepted, expired     bool
		wantErr               error
	}{
		{name: "exact independent callback", mainCalls: 1, ownerCalls: 1, accepted: true},
		{name: "replaced server", mutate: func(_ *core.Binding, p *core.EndpointProbe, _ *core.ProcessIncarnation, _ *digestProofObserver) {
			p.Server.StartTime = reused
		}},
		{name: "wrong marker", mutate: func(_ *core.Binding, p *core.EndpointProbe, _ *core.ProcessIncarnation, _ *digestProofObserver) {
			p.Panes[0].Marker.BindingID = "old"
		}},
		{name: "unproved pane start", mutate: func(_ *core.Binding, p *core.EndpointProbe, _ *core.ProcessIncarnation, _ *digestProofObserver) {
			p.Panes[0].Incarnation = nil
		}},
		{name: "pane reused", mutate: func(_ *core.Binding, p *core.EndpointProbe, _ *core.ProcessIncarnation, _ *digestProofObserver) {
			p.Panes[0].Incarnation = new(reused)
		}},
		{name: "supplied owner differs", mutate: func(_ *core.Binding, _ *core.EndpointProbe, owner *core.ProcessIncarnation, _ *digestProofObserver) {
			owner.StartIdentity = reused
		}},
		{name: "other provider session", mutate: func(b *core.Binding, _ *core.EndpointProbe, _ *core.ProcessIncarnation, _ *digestProofObserver) {
			b.Session.ProviderSessionID = new("other")
		}},
		{name: "plain process", mutate: func(b *core.Binding, _ *core.EndpointProbe, _ *core.ProcessIncarnation, _ *digestProofObserver) {
			b.Session.PlainProgram = new("agy")
		}},
		{name: "missing main ancestry", mutate: func(_ *core.Binding, _ *core.EndpointProbe, _ *core.ProcessIncarnation, o *digestProofObserver) {
			o.main = runtime.Incarnation{}
		}, mainCalls: 1},
		{name: "runtime PID reused", mutate: func(_ *core.Binding, _ *core.EndpointProbe, _ *core.ProcessIncarnation, o *digestProofObserver) {
			o.main.Start = reused
		}, mainCalls: 1},
		{name: "owner PID reused", mutate: func(_ *core.Binding, _ *core.EndpointProbe, _ *core.ProcessIncarnation, o *digestProofObserver) {
			o.owner.Incarnation.Start = reused
		}, mainCalls: 1, ownerCalls: 1},
		{name: "owner suspended", mutate: func(_ *core.Binding, _ *core.EndpointProbe, _ *core.ProcessIncarnation, o *digestProofObserver) {
			o.owner.State = runtime.Suspended
		}, mainCalls: 1, ownerCalls: 1},
		{name: "owner gone", mutate: func(_ *core.Binding, _ *core.EndpointProbe, _ *core.ProcessIncarnation, o *digestProofObserver) {
			o.owner.State = runtime.Gone
		}, mainCalls: 1, ownerCalls: 1},
		{name: "ancestry probe failed", mutate: func(_ *core.Binding, _ *core.EndpointProbe, _ *core.ProcessIncarnation, o *digestProofObserver) {
			o.mainErr = context.DeadlineExceeded
		}, mainCalls: 1, wantErr: context.DeadlineExceeded},
		{name: "owner probe failed", mutate: func(_ *core.Binding, _ *core.EndpointProbe, _ *core.ProcessIncarnation, o *digestProofObserver) {
			o.ownerErr = context.DeadlineExceeded
		}, mainCalls: 1, ownerCalls: 1, wantErr: context.DeadlineExceeded},
		{name: "context canceled during owner probe", mainCalls: 1, ownerCalls: 1, expired: true, wantErr: context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			marker := binding.Marker(identity)
			probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: binding.Server,
				Panes: []core.PaneObservation{{ID: binding.PaneID, PID: binding.PanePID, Incarnation: new(start), Marker: &marker}}}
			observer := &digestProofObserver{t: t, main: runtime.Incarnation{PID: 42, Start: start},
				owner: runtime.Observation{State: runtime.Alive, Incarnation: runtime.Incarnation{PID: 41, Start: start}}}
			candidate, expectedOwner := binding, owner
			if tc.mutate != nil {
				tc.mutate(&candidate, &probe, &expectedOwner, observer)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.expired {
				observer.onOwner = cancel
			}
			got, err := ProveDigestStop(ctx, observer, 45, identity, candidate, probe, thread, expectedOwner)
			var want core.ProcessIncarnation
			if tc.accepted {
				want = main
			}
			if got != want || !errors.Is(err, tc.wantErr) || observer.mainCalls != tc.mainCalls || observer.ownerCalls != tc.ownerCalls {
				t.Fatalf("proof = %+v, %v, probes = %d/%d, want %+v, %v, %d/%d",
					got, err, observer.mainCalls, observer.ownerCalls, want, tc.wantErr, tc.mainCalls, tc.ownerCalls)
			}
		})
	}
}
