package digest

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type digestRuntimeObserverFunc func(context.Context, int) (runtime.Observation, error)

func (f digestRuntimeObserverFunc) Observe(ctx context.Context, pid int) (runtime.Observation, error) {
	return f(ctx, pid)
}

func TestAgyDigestUsesAdmittedRuntimeAndOptionalOwner(t *testing.T) {
	const ownerStart = "ps-v1:Sun Nov 29 10:30:00 2026"
	const runtimeStart = "ps-v1:Sun Nov 29 10:30:01 2026"
	for _, tc := range []struct {
		name      string
		hasOwner  bool
		reusedPID int
		want      bool
	}{
		{"managed", true, 0, true},
		{"independent", false, 0, true},
		{"runtime reused", true, 20, false},
		{"owner reused", true, 10, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session := core.BindingSessionState{RuntimeState: "running", Runtime: &core.ProcessIncarnation{PID: 20, StartIdentity: runtimeStart}}
			if tc.hasOwner {
				session.LaunchOwner = &core.ProcessIncarnation{PID: 10, StartIdentity: ownerStart}
			}
			observer := digestRuntimeObserverFunc(func(_ context.Context, pid int) (runtime.Observation, error) {
				start := map[int]string{10: ownerStart, 20: runtimeStart}[pid]
				if pid == tc.reusedPID {
					start = "ps-v1:Sun Nov 29 10:30:02 2026"
				}
				return runtime.Observation{State: runtime.Alive, Incarnation: runtime.Incarnation{PID: pid, Start: start}}, nil
			})
			live, err := agyDigestRuntimeLive(t.Context(), observer, session)
			if err != nil || live != tc.want {
				t.Fatalf("admitted process liveness = %v, %v, want %v", live, err, tc.want)
			}
		})
	}
}

func TestLaunchGuardRechecksExactLaunchAndContinuation(t *testing.T) {
	for _, state := range []string{"verified", "continuation", "replaced", "different_driver", "lost_during_probe"} {
		t.Run(state, func(t *testing.T) {
			providerSession := "remembered-session"
			launch := core.DigestLaunchFence{
				Driver: core.DriverCodex, ProviderSession: providerSession,
				Expected: core.Binding{ID: "binding", IdentityID: "worker", PaneID: "%5", Server: core.ServerEvidence{Host: "tmux", Socket: "/private/socket"},
					Session: core.BindingSessionState{RuntimeState: "running", ProviderSessionID: &providerSession,
						LaunchOwner: &core.ProcessIncarnation{PID: 123, StartIdentity: "owner"},
						Runtime:     &core.ProcessIncarnation{PID: 456, StartIdentity: "runtime"}}},
			}
			sent, reads, probes := 0, 0, 0
			guard := LaunchGuard{
				ReadLaunch: func(_ context.Context, id core.IdentityID) (*core.DigestLaunchFence, error) {
					reads++
					if id != "worker" {
						t.Fatalf("read identity %q", id)
					}
					if (reads >= 3 && state == "continuation") || (reads == 2 && state == "lost_during_probe") {
						return nil, nil
					}
					current := launch
					if reads >= 3 && state == "replaced" {
						current.Expected.ID = "replacement"
					}
					return &current, nil
				},
				prove: tmuxIdleProof(func(_ context.Context, ref ports.PaneRef) (core.EndpointProbe, error) {
					probes++
					if ref.Server != launch.Expected.Server.Socket || ref.PaneID != launch.Expected.PaneID {
						t.Fatalf("unexpected pane %+v", ref)
					}
					return core.EndpointProbe{State: core.EndpointProbeLive}, nil
				}, func(_ context.Context, id core.Identity, b core.Binding, probe core.EndpointProbe) (runtime.BoundProvider, error) {
					if id.ID != launch.Expected.IdentityID || probe.State != core.EndpointProbeLive {
						t.Fatalf("runtime proof got %+v, %+v", id, probe)
					}
					name := string(launch.Driver)
					if state == "different_driver" {
						name = "claude"
					}
					return runtime.BoundProvider{Name: name, Incarnation: runtime.Incarnation{PID: int(b.Session.Runtime.PID), Start: b.Session.Runtime.StartIdentity}}, nil
				}, nil),
				send: func(_ context.Context, target core.DigestLaunchFence, text string, _ idleRecheck) (ports.DeliveryOutcome, bool, error) {
					sent++
					if target.Expected.ID != launch.Expected.ID || text != "summary" {
						t.Fatalf("wrong delivery: %+v %q", target, text)
					}
					return ports.DeliveryDelivered, true, nil
				},
			}
			idle, err := guard.Prepare(t.Context(), "worker")
			if state == "different_driver" || state == "lost_during_probe" {
				if err != nil || idle != nil || sent != 0 {
					t.Fatalf("unverified launch exposed: %+v, %v, %d", idle, err, sent)
				}
				return
			}
			if err != nil || idle == nil || idle.Launch.Expected.ID != launch.Expected.ID {
				t.Fatalf("no exact launch: %+v, %v", idle, err)
			}
			outcome, started, err := idle.Send(t.Context(), "summary")
			if state == "verified" {
				if err != nil || outcome != ports.DeliveryDelivered || !started || sent != 1 || probes != 2 {
					t.Fatalf("delivery = %v, %v, %v (sent %d, probes %d)", outcome, started, err, sent, probes)
				}
				if outcome, _, _ := idle.Send(t.Context(), "summary"); outcome != ports.DeliveryNotStarted || sent != 1 {
					t.Fatalf("replayed guarded send: %v (sent %d)", outcome, sent)
				}
			} else if err != nil || outcome != ports.DeliveryNotStarted || started || sent != 0 {
				t.Fatalf("lost readiness still delivered: %v, %v, %v (sent %d)", outcome, started, err, sent)
			}
		})
	}
}

func TestNonTmuxIdleProofChecksEndpointThenExactProcesses(t *testing.T) {
	const start = "ps-v1:Mon Jan 2 15:04:05 2006"
	paneStart := start
	const replacement = "ps-v1:Mon Jan 2 15:04:06 2006"
	for _, host := range []string{"pty", "fixture"} {
		for _, state := range []string{"live", "marker drift", "unknown endpoint", "host error", "runtime drift", "owner suspended", "owner error", "post-claim owner drift", "ownerless", "ended", "legacy ended", "off-pane ended", "broken ancestry"} {
			t.Run(host+"/"+state, func(t *testing.T) {
				session := "remembered-session"
				binding := core.Binding{
					ID: "binding", IdentityID: "worker", PaneID: "pane", PanePID: 40, PaneIncarnation: &paneStart,
					Server: core.ServerEvidence{Host: host, Socket: "/private/socket", PID: 39, ID: "server"},
					Session: core.BindingSessionState{RuntimeState: "running", ProviderSessionID: &session,
						Runtime:     &core.ProcessIncarnation{PID: 40, StartIdentity: start},
						LaunchOwner: &core.ProcessIncarnation{PID: 41, StartIdentity: start}},
				}
				if state == "ownerless" {
					binding.Session.LaunchOwner = nil
				}
				if state == "ended" || state == "off-pane ended" || state == "broken ancestry" {
					binding.Session.RuntimeState = "ended"
				}
				if state == "legacy ended" {
					ended := "ended"
					binding.Session.RuntimeState = "unknown"
					binding.Session.LastTransition = &ended
				}

				launch := core.DigestLaunchFence{Expected: binding, Driver: core.DriverClaude, ProviderSession: session}
				marker := &core.BindingMarker{Name: "Worker", CanonicalName: "worker", BindingID: binding.ID,
					IdentityID: binding.IdentityID, ServerID: binding.Server.ID, PanePID: binding.PanePID}
				pane := core.PaneObservation{ID: binding.PaneID, PID: binding.PanePID, Incarnation: binding.PaneIncarnation, Marker: marker}
				if state == "marker drift" {
					marker.BindingID = "other"
				}
				var events []string
				afterClaim := false
				sent := 0
				guard := LaunchGuard{
					ReadLaunch: func(context.Context, core.IdentityID) (*core.DigestLaunchFence, error) {
						events = append(events, "read")
						return &launch, nil
					},
					prove: nonTmuxIdleProof(func(context.Context, core.Binding) (core.EndpointProbe, error) {
						events = append(events, "endpoint")
						if state == "host error" {
							return core.EndpointProbe{}, errors.New("snapshot failed")
						}
						if state == "unknown endpoint" {
							return core.EndpointProbe{State: core.EndpointProbeUnknown}, nil
						}
						return core.EndpointProbe{State: core.EndpointProbeLive, Server: binding.Server, Panes: []core.PaneObservation{pane}}, nil
					}, func(_ context.Context, pid int) (runtime.Observation, error) {
						got := runtime.Observation{State: runtime.Alive, Incarnation: runtime.Incarnation{PID: pid, Start: start}}
						switch pid {
						case 40:
							events = append(events, "runtime")
							if state == "runtime drift" {
								got.Incarnation.Start = replacement
							}
						case 41:
							events = append(events, "owner")
							if state == "owner suspended" {
								got.State = runtime.Suspended
							}
							if state == "owner error" {
								return runtime.Observation{}, errors.New("owner probe failed")
							}
							if state == "post-claim owner drift" && afterClaim {
								got.Incarnation.Start = replacement
							}
						default:
							t.Fatalf("unexpected probe: %d", pid)
						}
						return got, nil
					}, func(_ context.Context, pid int) ([]int, error) {
						events = append(events, "ancestry")
						if pid != 40 {
							t.Fatalf("unexpected ancestry for %d", pid)
						}
						switch state {
						case "off-pane ended":
							return []int{41, 1}, nil
						case "broken ancestry":
							return nil, errors.New("incomplete ancestry")
						default:
							return []int{40, 1}, nil
						}
					}),
					send: func(context.Context, core.DigestLaunchFence, string, idleRecheck) (ports.DeliveryOutcome, bool, error) {
						events = append(events, "send")
						sent++
						return ports.DeliveryDelivered, false, nil
					},
				}
				target, err := guard.Prepare(t.Context(), binding.IdentityID)
				if err != nil {
					t.Fatal(err)
				}
				want := []string{"read", "endpoint"}
				switch state {
				case "runtime drift":
					want = append(want, "runtime")
				case "owner suspended", "owner error":
					want = append(want, "runtime", "owner")
				case "off-pane ended", "broken ancestry":
					want = append(want, "runtime", "ancestry")
				case "live", "post-claim owner drift", "ownerless", "ended", "legacy ended":
					proof := []string{"runtime"}
					if state == "ended" || state == "legacy ended" {
						proof = append(proof, "ancestry")
					}
					if state != "ownerless" {
						proof = append(proof, "owner")
					}
					want = append(want, proof...)
					want = append(want, "read")
					if target == nil {
						t.Fatalf("exact proof failed: %v", events)
					}
					afterClaim = true
					outcome, started, err := target.Send(t.Context(), "checklist")
					expected := ports.DeliveryNotStarted
					want = append(want, "read", "endpoint")
					want = append(want, proof...)
					if state != "post-claim owner drift" {
						expected = ports.DeliveryDelivered
						want = append(want, "read", "send")
					}
					if err != nil || started || outcome != expected {
						t.Fatalf("post-claim outcome = %v, %v, %v", outcome, started, err)
					}
				}
				if !slices.Equal(events, want) || (target != nil) != afterClaim || sent > 1 {
					t.Fatalf("readiness = %v, events = %v, want %v", target != nil, events, want)
				}
			})
		}
	}
}

type idleClaimFixture struct {
	checklistFixture
	afterClaim func()
}

func (f *idleClaimFixture) Claim(ctx context.Context, claim core.DigestClaim) (*core.DigestChecklist, error) {
	batch, err := f.checklistFixture.Claim(ctx, claim)
	if batch != nil {
		f.afterClaim()
	}
	return batch, err
}

func TestNonTmuxIdleClaimSettlesExactAttemptAfterDrift(t *testing.T) {
	session := "remembered-session"
	launch := core.DigestLaunchFence{Driver: core.DriverClaude, ProviderSession: session,
		Expected: core.Binding{IdentityID: "worker", Server: core.ServerEvidence{Host: "pty", Socket: "/private/socket"},
			Session: core.BindingSessionState{RuntimeState: "running", ProviderSessionID: &session,
				Runtime:     &core.ProcessIncarnation{PID: 40, StartIdentity: "runtime"},
				LaunchOwner: &core.ProcessIncarnation{PID: 41, StartIdentity: "owner"}}}}
	ready := true
	guard := LaunchGuard{
		ReadLaunch: func(context.Context, core.IdentityID) (*core.DigestLaunchFence, error) {
			return &launch, nil
		},
		prove: func(context.Context, core.DigestLaunchFence) (bool, error) { return ready, nil },
		send: func(context.Context, core.DigestLaunchFence, string, idleRecheck) (ports.DeliveryOutcome, bool, error) {
			t.Fatal("transport reached after the claimed launch changed")
			return ports.DeliveryUncertain, false, nil
		},
	}
	target, err := guard.Prepare(t.Context(), launch.Expected.IdentityID)
	if err != nil || target == nil {
		t.Fatalf("prepare idle launch: %+v, %v", target, err)
	}
	message := "held checklist"
	fixture := &idleClaimFixture{
		checklistFixture: checklistFixture{readSize: 1, items: []core.DigestItem{{
			DigestItemEvidence: core.DigestItemEvidence{Sequence: 1}, RequestID: "req_09175482-a733-409c-b94e-05f93de8e1a8",
			Source: core.DigestSourceIncoming, Kind: core.DigestKindReview, Prompt: &message,
		}}},
		afterClaim: func() { ready = false },
	}
	outcome, err := DeliverChecklist(t.Context(), fixture, ClaimInput{
		IdentityID: launch.Expected.IdentityID, Opportunity: core.DigestOpportunityIdle, NowMs: 5000,
		Launch: &target.Launch, AllowSummary: true,
	}, target.Send)
	if err != nil || outcome == nil || *outcome != ports.DeliveryNotStarted || len(fixture.settled) != 1 {
		t.Fatalf("delivery = %v, %v, settlements = %+v", outcome, err, fixture.settled)
	}
	claim, settle := fixture.claim, fixture.settled[0]
	if claim.Launch != &target.Launch || settle.ChecklistID != claim.ChecklistID || settle.AttemptToken != claim.AttemptToken ||
		settle.IdentityID != claim.IdentityID || settle.Outcome != core.DigestStateDefinitelyUnsent || settle.MessageStarted {
		t.Fatalf("claim %+v, settlement %+v", claim, settle)
	}
}

func TestLaunchGuardRechecksRememberedPiOnEveryHost(t *testing.T) {
	for _, tc := range []struct {
		host   string
		drift  bool
		want   bool
		probes int
	}{
		{host: "fixture", want: true, probes: 1},
		{host: "pty", want: true, probes: 1},
		{host: "fixture", drift: true, probes: 1},
		{host: "tmux", want: true, probes: 1},
		{host: "tmux", drift: true, probes: 1},
	} {
		name := tc.host
		if tc.drift {
			name += "/drift"
		}
		t.Run(name, func(t *testing.T) {
			session := "remembered-pi"
			launch := core.DigestLaunchFence{Driver: "pi", ProviderSession: session, Expected: core.Binding{
				IdentityID: "worker", Server: core.ServerEvidence{Host: tc.host, Socket: "/private/socket"},
				Session: core.BindingSessionState{ProviderSessionID: &session, Runtime: &core.ProcessIncarnation{PID: 123, StartIdentity: "exact"}},
			}}
			reads, probes := 0, 0
			guard := LaunchGuard{
				ReadLaunch: func(context.Context, core.IdentityID) (*core.DigestLaunchFence, error) {
					reads++
					if tc.drift && reads > 1 {
						return nil, nil
					}
					return &launch, nil
				},
				prove: func(context.Context, core.DigestLaunchFence) (bool, error) {
					probes++
					return true, nil
				},
			}
			prepared, err := guard.Prepare(t.Context(), "worker")
			if err != nil || (prepared != nil) != tc.want || probes != tc.probes {
				t.Fatalf("prepared = %v, probes = %d, err = %v", prepared != nil, probes, err)
			}
		})
	}
}
