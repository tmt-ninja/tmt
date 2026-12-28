package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

type liveRequestFake struct {
	talkWaitFake
	claim  func(core.ReleasedWakeQuery) (core.ReleasedWakeClaim, error)
	wake   func(core.ReleasedWakeProof) (*core.ReleasedWakePayload, error)
	settle func(core.ReleasedWakeSettlement) error
}

// The fake recipients never capture replies (#7126), so talk types the
// ordinary request frame.
func (liveRequestFake) ReplyCapturingDriver(context.Context, core.IdentityID) (core.DriverName, error) {
	return "", nil
}

func (liveRequestFake) StartReplyCapture(context.Context, core.RequestID, string) (bool, error) {
	return false, nil
}

func (f liveRequestFake) ClaimReleasedWake(_ context.Context, query core.ReleasedWakeQuery) (core.ReleasedWakeClaim, error) {
	return f.claim(query)
}

func (f liveRequestFake) ReadClaimedWake(_ context.Context, proof core.ReleasedWakeProof) (*core.ReleasedWakePayload, error) {
	return f.wake(proof)
}

func (f liveRequestFake) SettleReleasedWake(_ context.Context, settlement core.ReleasedWakeSettlement) error {
	return f.settle(settlement)
}

type talkRecoveryRepo struct {
	callerBindingRepo
	preferred core.DriverName
	commit    func(core.Identity, core.Binding, core.ProcessIncarnation) *core.Binding
	lost      func(core.Identity, core.Binding) *core.Binding
}

func (r *talkRecoveryRepo) ReadPreferredDriver(core.IdentityID) (*core.DriverName, error) {
	driver := r.preferred
	if driver == "" {
		driver = core.DriverClaude
	}
	return &driver, nil
}

func (r *talkRecoveryRepo) RecoverRuntime(identity core.Identity, expected core.Binding, driver core.DriverName, replacement core.ProcessIncarnation, _ uint64) (*core.Binding, error) {
	if preferred, _ := r.ReadPreferredDriver(identity.ID); driver != *preferred {
		return nil, nil
	}
	return r.commit(identity, expected, replacement), nil
}

func (r *talkRecoveryRepo) RecordRuntimeLost(identity core.Identity, expected core.Binding, _ uint64) (*core.Binding, error) {
	return r.lost(identity, expected), nil
}

type talkRecoveryStore struct {
	ports.Store
	tx listingTestTx
}

func (s talkRecoveryStore) MemberQuestion(context.Context, core.IdentityID) (ports.MemberInput, error) {
	return ports.MemberInput{Driver: core.DriverClaude}, nil
}

func (s talkRecoveryStore) Read(_ context.Context, fn func(ports.StoreTx) error) error {
	return fn(s.tx)
}

func (s talkRecoveryStore) Write(_ context.Context, fn func(ports.StoreTx) error) error {
	return fn(s.tx)
}

func TestNamedTalkRecoversClaudeBeforeEnqueueAndDelivery(t *testing.T) {
	records, recipient, sender := requestIdentitiesFixture()
	old := core.ProcessIncarnation{PID: 30, StartIdentity: "incumbent-start"}
	replacement := core.ProcessIncarnation{PID: 40, StartIdentity: "replacement-start"}
	binding := core.Binding{
		ID: "owned-binding", IdentityID: recipient.ID, PaneID: "%7", PanePID: 20, PaneIncarnation: new("pane-start"),
		Server:  core.ServerEvidence{Host: "tmux", Socket: "/private/tmp/go-talk-fixture.sock", ID: "server", PID: 10, StartTime: "start"},
		Session: core.BindingSessionState{RuntimeState: "running", Runtime: &old, ProviderSessionID: new("old-session")},
	}
	marker := binding.Marker(*recipient)
	pane := ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID}
	for _, refused := range []bool{false, true} {
		name := "committed"
		if refused {
			name = "stale write"
		}
		t.Run(name, func(t *testing.T) {
			var touches []string
			repo := &talkRecoveryRepo{callerBindingRepo: callerBindingRepo{row: binding, writes: &touches}}
			expected := binding
			if !refused {
				expected.Session = core.BindingSessionState{RuntimeState: "running", LastTransition: new("started"), Runtime: &replacement}
			}
			var committed, delivered bool
			var samples int
			repo.commit = func(identity core.Identity, prior core.Binding, candidate core.ProcessIncarnation) *core.Binding {
				if identity != *recipient || !reflect.DeepEqual(prior, binding) || candidate != replacement || committed {
					t.Fatalf("unexpected recovery write: %+v %+v %+v", identity, prior, candidate)
				}
				committed = true
				if refused {
					return nil
				}
				repo.row = expected
				return &repo.row
			}

			var request core.RequestID
			var attempt core.AttemptID
			generation := core.WakeClaimGeneration{1}
			app := application{
				store: talkRecoveryStore{tx: listingTestTx{identities: records.records, bindings: repo}},
				caller: callerSelector{probe: func(_ context.Context, ref ports.PaneRef) (core.EndpointProbe, error) {
					if ref != pane {
						t.Fatalf("probe = %+v", ref)
					}
					return core.EndpointProbe{
						State: core.EndpointProbeLive, Server: binding.Server,
						Panes: []core.PaneObservation{{ID: pane.PaneID, PID: binding.PanePID, Incarnation: binding.PaneIncarnation, Marker: &marker}},
					}, nil
				}},
				live: liveTalkHost{
					// The status reads and resolution's read see the same
					// live pane as the caller probe above.
					listing: func(context.Context, core.Binding) (core.EndpointProbe, error) {
						return core.EndpointProbe{
							State: core.EndpointProbeLive, Server: binding.Server,
							Panes: []core.PaneObservation{{ID: pane.PaneID, PID: binding.PanePID, Incarnation: binding.PaneIncarnation, Marker: &marker}},
						}, nil
					},
					runtimeLiveness: func(_ context.Context, incumbent core.ProcessIncarnation) (runtime.State, error) {
						samples++
						if samples == 2 && !refused && incumbent == replacement {
							return runtime.Alive, nil
						}
						if incumbent != old {
							t.Fatalf("checked wrong incumbent: %+v", incumbent)
						}
						if samples == 2 && refused {
							return runtime.Unknown, nil
						}
						return runtime.Gone, nil
					},
					replacement: func(_ context.Context, pid uint64, driver core.DriverName) (core.ProcessIncarnation, error) {
						if pid != binding.PanePID || driver != core.DriverClaude {
							t.Fatalf("observed wrong pane or driver: %d %s", pid, driver)
						}
						return replacement, nil
					},
					driver: func(_ context.Context, _ core.Identity, current core.Binding, _ core.EndpointProbe) (ports.Driver, error) {
						if refused {
							return nil, nil
						}
						if !reflect.DeepEqual(current, expected) {
							t.Fatalf("readiness received stale runtime: %+v", current)
						}
						return claude.Driver{}, nil
					},
					deliver: func(_ context.Context, _ home.Root, target delivery.PasteTarget, input ports.DeliveryInput) (talkPaste, error) {
						if refused || delivered || !reflect.DeepEqual(target.Binding, &expected) || !strings.HasPrefix(input.Text, "hello\n") {
							t.Fatalf("unexpected input or target: %+v %+v", target, input)
						}
						delivered = true
						return talkPaste{Outcome: ports.DeliveryDelivered}, nil
					},
				},
				requests: liveRequestFake{
					talkWaitFake: talkWaitFake{RequestService: heldTalkRequests{accept: func(in core.PrepareRequest, enqueue bool) (core.PreparedRequest, error) {
						if !enqueue || !committed || !reflect.DeepEqual(repo.row, expected) {
							t.Fatalf("enqueue before recovery decision: %+v", repo.row.Session)
						}
						request, attempt = in.RequestID, in.AttemptID
						return core.PreparedRequest{RequestID: request, AttemptID: attempt, Receipt: "fixture"}, nil
					}}},
					claim: func(core.ReleasedWakeQuery) (core.ReleasedWakeClaim, error) {
						return core.ReleasedWakeClaim{Claimed: true, Generation: &generation}, nil
					},
					wake: func(core.ReleasedWakeProof) (*core.ReleasedWakePayload, error) {
						return &core.ReleasedWakePayload{Attempt: core.RequestAttempt{RequestID: request, AttemptID: attempt}, Message: "hello"}, nil
					},
					settle: func(result core.ReleasedWakeSettlement) error {
						want := core.WakeSent
						if refused {
							want = core.WakeUnavailable
						}
						if result.Outcome != want {
							t.Fatalf("settlement: got %v, want %v", result.Outcome, want)
						}
						return nil
					},
				},
			}
			senderName := string(sender.Name)
			report := app.talk(t.Context(), talkPlan{
				root: home.Root{Dir: t.TempDir()}, sender: &senderName, target: string(recipient.Name),
				message: "hello", timeout: time.Second, detach: true,
			})
			if refused {
				failed, ok := report.(*output.Failure)
				if !ok || failed.Code != "DELIVERY_PREPARATION_FAILED" || delivered {
					t.Fatalf("stale recovery granted input: %+v", report)
				}
			} else if report.ExitStatus() != 0 || !delivered {
				t.Fatalf("recovered talk did not deliver: %+v", report)
			}
		})
	}
}

func TestNamedTalkQueuesOnlyAProvenLostRuntime(t *testing.T) {
	records, recipient, sender := requestIdentitiesFixture()
	runtimeKey := core.ProcessIncarnation{PID: 30, StartIdentity: "old-codex"}
	binding := core.Binding{
		ID: "owned-binding", IdentityID: recipient.ID, PaneID: "%7", PanePID: 20, PaneIncarnation: new("pane-start"),
		Server: core.ServerEvidence{Host: "tmux", Socket: "/private/tmp/go-talk-fixture.sock", ID: "server", PID: 10, StartTime: "start"},
		Session: core.BindingSessionState{RuntimeState: "unknown", LastTransition: new("ended"), Runtime: &runtimeKey,
			ProviderSessionID: new("old-session")},
	}
	marker := binding.Marker(*recipient)
	for _, tc := range []struct {
		name                         string
		initial, fresh               runtime.State
		initialErr, replacementErr   error
		stale, wantWrite, wantQueued bool
	}{
		{name: "gone", initial: runtime.Gone, fresh: runtime.Gone, wantWrite: true, wantQueued: true},
		{name: "lookup failure after exact loss", initial: runtime.Gone, fresh: runtime.Gone, replacementErr: errors.New("lookup failed"),
			wantWrite: true, wantQueued: true},
		// The loss was written and its key kept, but native samples the
		// runtime again at the second status read of a present pane
		// (host/driver.rs :242-260): a fresh Unknown is not Offline.
		{name: "gone and written, then unknown", initial: runtime.Gone, fresh: runtime.Unknown, wantWrite: true},
		{name: "inconclusive then gone", initial: runtime.Unknown, fresh: runtime.Gone, wantQueued: true},
		{name: "probe error then unknown", initial: runtime.Gone, initialErr: errors.New("probe failed"), fresh: runtime.Unknown},
		{name: "CAS miss then gone", initial: runtime.Gone, stale: true, fresh: runtime.Gone, wantWrite: true, wantQueued: true},
		{name: "CAS miss then unknown", initial: runtime.Gone, stale: true, fresh: runtime.Unknown, wantWrite: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var write, enqueued, settled, released bool
			var samples, listings int
			var request core.RequestID
			var attempt core.AttemptID
			var touches []string
			repo := &talkRecoveryRepo{callerBindingRepo: callerBindingRepo{row: binding, writes: &touches}, preferred: core.DriverCodex}
			repo.lost = func(identity core.Identity, expected core.Binding) *core.Binding {
				if identity != *recipient || !reflect.DeepEqual(expected, binding) || write {
					t.Fatalf("unexpected loss CAS: %+v", expected)
				}
				write = true
				if tc.stale {
					return nil
				}
				repo.row.Session.RuntimeState = "ended"
				return &repo.row
			}
			generation := core.WakeClaimGeneration{1}
			app := application{
				store: talkRecoveryStore{tx: listingTestTx{identities: records.records, bindings: repo}},
				caller: callerSelector{probe: func(context.Context, ports.PaneRef) (core.EndpointProbe, error) {
					return core.EndpointProbe{State: core.EndpointProbeLive, Server: binding.Server,
						Panes: []core.PaneObservation{{ID: binding.PaneID, PID: binding.PanePID, Incarnation: binding.PaneIncarnation, Marker: &marker}}}, nil
				}},
				live: liveTalkHost{
					runtimeLiveness: func(_ context.Context, incumbent core.ProcessIncarnation) (runtime.State, error) {
						if incumbent != runtimeKey {
							t.Fatalf("checked wrong incumbent: %+v", incumbent)
						}
						samples++
						if samples == 1 {
							return tc.initial, tc.initialErr
						}
						return tc.fresh, nil
					},
					replacement: func(context.Context, uint64, core.DriverName) (core.ProcessIncarnation, error) {
						if tc.initial != runtime.Gone || tc.initialErr != nil {
							t.Fatal("looked for a replacement without conclusive loss")
						}
						return core.ProcessIncarnation{}, tc.replacementErr
					},
					driver: func(context.Context, core.Identity, core.Binding, core.EndpointProbe) (ports.Driver, error) {
						if tc.wantQueued {
							t.Fatal("offline queue reached live readiness")
						}
						return nil, nil
					},
					// Native's status reads twice for a present pane, before
					// and after recovery (delivery.rs :349-365), and Offline
					// ends it there; only an undecided recipient reaches
					// resolution's own third read.
					listing: func(context.Context, core.Binding) (core.EndpointProbe, error) {
						listings++
						return core.EndpointProbe{State: core.EndpointProbeLive, Server: binding.Server,
							Panes: []core.PaneObservation{{ID: binding.PaneID, PID: binding.PanePID, Incarnation: binding.PaneIncarnation, Marker: &marker}}}, nil
					},
					deliver: func(context.Context, home.Root, delivery.PasteTarget, ports.DeliveryInput) (talkPaste, error) {
						t.Fatal("unavailable runtime received input")
						return talkPaste{Outcome: ports.DeliveryNotStarted}, nil
					},
				},
				requests: liveRequestFake{
					talkWaitFake: talkWaitFake{
						release: func(_ context.Context, id core.AttemptID) error {
							if tc.wantQueued || id != attempt || released {
								t.Fatalf("unexpected observer release for %s", id)
							}
							released = true
							return nil
						},
						RequestService: heldTalkRequests{accept: func(in core.PrepareRequest, enqueue bool) (core.PreparedRequest, error) {
							if !enqueue || in.Wait == tc.wantQueued || write != tc.wantWrite || enqueued {
								t.Fatalf("unexpected acceptance: %+v", in)
							}
							enqueued, request, attempt = true, in.RequestID, in.AttemptID
							return core.PreparedRequest{RequestID: request, AttemptID: in.AttemptID}, nil
						}}},
					claim: func(q core.ReleasedWakeQuery) (core.ReleasedWakeClaim, error) {
						if !enqueued || q.RequestID != request || q.RecipientID != recipient.ID {
							t.Fatalf("unexpected wake claim: %+v", q)
						}
						return core.ReleasedWakeClaim{Claimed: true, Generation: &generation}, nil
					},
					wake: func(core.ReleasedWakeProof) (*core.ReleasedWakePayload, error) {
						if tc.wantQueued {
							t.Fatal("offline queue read a transport payload")
						}
						return &core.ReleasedWakePayload{Attempt: core.RequestAttempt{RequestID: request, AttemptID: attempt}, Message: "queue only"}, nil
					},
					settle: func(in core.ReleasedWakeSettlement) error {
						if in.Proof.RequestID != request || in.Outcome != core.WakeUnavailable || settled {
							t.Fatalf("unexpected settlement: %+v", in)
						}
						settled = true
						return nil
					},
				},
			}
			senderName := string(sender.Name)
			report := app.talk(t.Context(), talkPlan{
				root: home.Root{Dir: t.TempDir()}, sender: &senderName, target: string(recipient.Name),
				message: "queue only", timeout: time.Second,
			})
			if tc.wantQueued {
				queued, ok := report.(talkReport)
				if !ok || queued.Status != "queued" || !queued.Offline || !settled {
					t.Fatalf("expected a settled offline request: %+v", report)
				}
				// Native recipient_recovery for a bound recipient
				// (talk_command.rs :163-169), not the unbound inbox hints.
				recovery := "The recipient must pull with " + flavor.Binary + " inbox --identity Worker --json. In the recipient's pane, " +
					"start a new turn or session, or run " + flavor.Binary + " resume Worker there to repair live delivery."
				if queued.Suggestion != recovery {
					t.Fatalf("offline suggestion = %q, want %q", queued.Suggestion, recovery)
				}
			} else if failure, ok := report.(*output.Failure); !ok || failure.Code != "DELIVERY_PREPARATION_FAILED" || !enqueued || !settled || !released {
				t.Fatalf("unproved loss bypassed the live readiness fence: %+v", report)
			}
			// One sample for recovery and a fresh one after the second
			// status read, also after a committed loss.
			if samples != 2 || write != tc.wantWrite {
				t.Fatalf("samples = %d, loss write = %t; want 2, %t", samples, write, tc.wantWrite)
			}
			wantListings := 3
			if tc.wantQueued {
				wantListings = 2
			}
			if listings != wantListings {
				t.Fatalf("listed the recipient's server %d times, want %d", listings, wantListings)
			}
		})
	}
}

func TestOfflineTalkSettlesItsClaimWithoutReadingForTransport(t *testing.T) {
	const recipient = core.IdentityID("fixture-recipient")
	prepared := core.PreparedRequest{RequestID: "fixture-request"}
	proof := core.ReleasedWakeProof{RequestID: prepared.RequestID, RecipientID: recipient, Generation: core.WakeClaimGeneration{1}}
	var settled bool
	store, _, _ := requestIdentitiesFixture()
	app := application{store: store, requests: liveRequestFake{
		claim: func(got core.ReleasedWakeQuery) (core.ReleasedWakeClaim, error) {
			if want := (core.ReleasedWakeQuery{RequestID: proof.RequestID, RecipientID: recipient}); got != want {
				t.Fatalf("offline wake claim = %+v, want %+v", got, want)
			}
			return core.ReleasedWakeClaim{Claimed: true, Generation: &proof.Generation}, nil
		},
		wake: func(core.ReleasedWakeProof) (*core.ReleasedWakePayload, error) {
			t.Fatal("offline acceptance tried to load transport input")
			return nil, nil
		},
		settle: func(got core.ReleasedWakeSettlement) error {
			if got.Proof != proof || got.Outcome != core.WakeUnavailable || settled {
				t.Fatalf("unexpected offline settlement %+v", got)
			}
			settled = true
			return nil
		},
	}}
	report := talkReport{RequestID: prepared.RequestID, RecipientIdentityID: recipient, Status: "queued", Offline: true, boundOffline: true}
	got, ok := app.deliverQueuedTalk(t.Context(), talkPlan{timeout: time.Second},
		delivery.PasteTarget{Identity: core.Identity{ID: recipient}}, prepared, report, false, "").(talkReport)
	if !ok || !settled || got != report {
		t.Fatalf("offline report = %+v, settled = %t", got, settled)
	}
}

func TestLiveTalkFencesDeliveryAndSettlesBeforeReadingFinal(t *testing.T) {
	store, recipient, _ := requestIdentitiesFixture()
	start := "fixture-pane-start"
	binding := core.Binding{
		ID: "go-binding", IdentityID: recipient.ID, PaneID: "%7", PanePID: 20, PaneIncarnation: &start,
		Server: core.ServerEvidence{Host: "tmux", Socket: "/private/tmp/go-test.sock", ID: "go-server", PID: 10, StartTime: "start"},
	}
	marker := binding.Marker(*recipient)
	pane := ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID}
	const requestID = "req_11111111-0000-4000-8000-000000000000"
	const attemptID = "22222222-0000-4000-8000-000000000000"
	const receipt = "v2_AAAAAAAAAAAAAAAAAAAAAA"
	const message = "exact payload"
	prepared := core.PreparedRequest{RequestID: requestID, AttemptID: attemptID, Receipt: receipt}
	proof := core.ReleasedWakeProof{RequestID: requestID, RecipientID: recipient.ID, Generation: core.WakeClaimGeneration{1}}
	for _, tc := range []struct {
		pasteUncertain bool
		claude         channel.SendOutcome
	}{
		{claude: channel.SendUnsupported},
		{pasteUncertain: true, claude: channel.SendUnsupported},
		{claude: channel.SendUnacknowledged},
		{claude: channel.SendDenied},
	} {
		var actions []string
		checkID := func(id core.AttemptID) {
			t.Helper()
			if id != attemptID {
				t.Fatalf("attempt ID = %s", id)
			}
		}
		app := application{
			store: callerTestStore{tx: callerTestTx{
				identityTxFake: identityTxFake{records: store.records}, bindings: callerBindingRepo{row: binding},
			}},
			caller: callerSelector{probe: func(_ context.Context, ref ports.PaneRef) (core.EndpointProbe, error) {
				if ref != pane {
					t.Fatalf("probe = %+v", ref)
				}
				actions = append(actions, "probe")
				return core.EndpointProbe{
					State: core.EndpointProbeLive, Server: binding.Server,
					Panes: []core.PaneObservation{{ID: pane.PaneID, PID: binding.PanePID, Incarnation: &start, Marker: &marker}},
				}, nil
			}},
			live: liveTalkHost{
				driver: func(context.Context, core.Identity, core.Binding, core.EndpointProbe) (ports.Driver, error) {
					return codex.Driver{}, nil
				},
				capture: func(context.Context, ports.PaneRef, ports.CaptureOpts) (ports.Screen, error) {
					return ports.Screen{Pane: pane, Text: "› Ask Codex to do anything\n← for agents · ? for shortcuts\n"}, nil
				},
				deliver: func(_ context.Context, root home.Root, target delivery.PasteTarget, in ports.DeliveryInput) (talkPaste, error) {
					actions = append(actions, "deliver")
					if root.Dir != "/fixture" || target.Pane != pane || target.Identity.ID != recipient.ID ||
						!reflect.DeepEqual(target.Binding, &binding) || !strings.HasPrefix(in.Text, message+"\n\n") ||
						!strings.Contains(in.Text, "<tmt-reply from=\"a&lt;b\">\n"+flavor.Binary+" reply "+requestID+" --receipt "+receipt+" --message <text>") ||
						len(in.Submit) != 1 || in.Submit[0].Key != "Enter" {
						t.Fatalf("unexpected delivery frame or target: %+v, %+v", target, in)
					}
					if tc.pasteUncertain {
						return talkPaste{Outcome: ports.DeliveryUncertain}, errors.New("private transport detail")
					}
					return talkPaste{Outcome: ports.DeliveryDelivered}, nil
				},
			},
			requests: liveRequestFake{
				claim: func(query core.ReleasedWakeQuery) (core.ReleasedWakeClaim, error) {
					actions = append(actions, "claim")
					if query.RequestID != requestID || query.RecipientID != recipient.ID || query.ReceiptDeadlineMs != nil {
						t.Fatalf("claim = %+v", query)
					}
					return core.ReleasedWakeClaim{Claimed: true, Generation: &proof.Generation}, nil
				},
				wake: func(got core.ReleasedWakeProof) (*core.ReleasedWakePayload, error) {
					actions = append(actions, "wake")
					if got != proof {
						t.Fatalf("wake proof = %+v", got)
					}
					return &core.ReleasedWakePayload{Attempt: core.RequestAttempt{RequestID: requestID, AttemptID: attemptID}, Message: message}, nil
				},
				settle: func(got core.ReleasedWakeSettlement) error {
					actions = append(actions, "settle")
					want := core.WakeSent
					switch {
					case tc.pasteUncertain || tc.claude == channel.SendUnacknowledged:
						want = core.WakeUncertain
					case tc.claude == channel.SendDenied:
						want = core.WakeUnavailable
					}
					if got.Proof != proof || got.Outcome != want {
						t.Fatalf("settlement = %+v, want %v on exact proof", got, want)
					}
					return nil
				},
				talkWaitFake: talkWaitFake{
					read: func(_ context.Context, id core.RequestID) (core.ResponseLookup, error) {
						actions = append(actions, "read")
						if id != requestID {
							t.Fatalf("read request = %s", id)
						}
						return core.ResponseLookup{Status: core.ResponseAvailable, Final: &core.FinalResponse{RequestID: id, Body: "done"}}, nil
					},
					release: func(_ context.Context, id core.AttemptID) error {
						checkID(id)
						actions = append(actions, "release")
						return nil
					},
				},
			},
		}
		if tc.claude != channel.SendUnsupported {
			app.live.claudeSend = func(_ context.Context, _ home.Root, target delivery.PasteTarget, frame string) channel.SendResult {
				actions = append(actions, "claude")
				if target.Pane != pane || !reflect.DeepEqual(target.Binding, &binding) ||
					!strings.Contains(frame, flavor.Binary+" reply "+requestID+" --receipt "+receipt) {
					t.Fatalf("wrong exact channel target or receipt frame: %+v %q", target, frame)
				}
				return channel.SendResult{Outcome: tc.claude, Fault: channel.ChannelNotReady}
			}
		}
		result := app.deliverQueuedTalk(t.Context(),
			talkPlan{root: home.Root{Dir: "/fixture"}, target: "worker", timeout: time.Second, poll: time.Second},
			delivery.PasteTarget{Pane: pane, Binding: &binding, Identity: *recipient},
			prepared, talkReport{RequestID: requestID, Target: "worker", Pane: pane.PaneID}, true, "a<b")
		want := []string{"claim", "wake", "probe", "deliver", "settle"}
		if tc.claude != channel.SendUnsupported {
			want = []string{"claim", "wake", "claude", "settle"}
		}
		switch {
		case tc.claude == channel.SendDenied:
			failure, ok := result.(*output.Failure)
			// Native ChannelUnavailable (talk_command.rs :460-467) sets no delivery state.
			if !ok || failure.Code != "CHANNEL_NOT_READY" || failure.Request.DeliveryState != "" {
				t.Fatalf("denied channel result: %+v", result)
			}
		case tc.pasteUncertain:
			failure, ok := result.(*output.Failure)
			// Native talk_command.rs :550-561: no delivery state, no suggestion.
			if !ok || failure.Code != "DELIVERY_UNCERTAIN" || failure.Request.DeliveryState != "" || failure.Suggestion != "" ||
				failure.Message != "Recipient delivery did not complete; inspect the retained request." {
				t.Fatalf("uncertain result: %+v", result)
			}
		default:
			want = append(want, "read")
			done, ok := result.(talkReport)
			if !ok || done.Status != "completed" || done.Pane != pane.PaneID || done.Response == nil || *done.Response != "done" ||
				(done.DeliveryState == "uncertain") != (tc.claude == channel.SendUnacknowledged) {
				t.Fatalf("completed result: %+v", result)
			}
		}
		want = append(want, "release")
		if !reflect.DeepEqual(actions, want) {
			t.Fatalf("actions = %v, want %v", actions, want)
		}
	}
}

// Native host/driver.rs:293–324 and delivery.rs:561–577 classify a
// failed send-time evidence read as unavailable, before input begins.
func TestTalkSendTimeSnapshotFailureIsUnavailable(t *testing.T) {
	for _, err := range []error{context.DeadlineExceeded, errors.New("process evidence unavailable"), nil} {
		read := func(context.Context, ports.PaneRef) (core.EndpointProbe, error) {
			return core.EndpointProbe{}, err
		}
		app := application{
			caller: callerSelector{probe: read, snapshot: read},
			live: liveTalkHost{
				driver: func(context.Context, core.Identity, core.Binding, core.EndpointProbe) (ports.Driver, error) {
					t.Fatal("failed snapshot admitted a driver")
					return nil, nil
				},
				deliver: func(context.Context, home.Root, delivery.PasteTarget, ports.DeliveryInput) (talkPaste, error) {
					t.Fatal("failed snapshot admitted input")
					return talkPaste{}, nil
				},
			},
		}
		_, failure := app.liveDriverForInput(t.Context(), core.Identity{}, core.Binding{}, ports.PaneRef{}, false, false)
		if failure == nil || failure.Code != "DELIVERY_PREPARATION_FAILED" || failure.Status != 1 {
			t.Errorf("snapshot error %v classified as %+v", err, failure)
		}
	}
}

// Native talk_command.rs:536–551 reports a definite transport error with
// its prepare stage and cleanup detail for a named recipient.
func TestNamedTalkReportsTransportPreparationFailure(t *testing.T) {
	app := application{live: liveTalkHost{
		deliver: func(context.Context, home.Root, delivery.PasteTarget, ports.DeliveryInput) (talkPaste, error) {
			return talkPaste{Outcome: ports.DeliveryNotStarted}, delivery.AtStage(delivery.StagePrepare, process.ErrChildCleanupUnconfirmed)
		},
	}}
	target := delivery.PasteTarget{
		Pane:    ports.PaneRef{PaneID: "%1"},
		Binding: &core.Binding{Server: core.ServerEvidence{Host: "tmux"}, Session: core.BindingSessionState{RuntimeState: "unknown"}},
	}
	report := talkReport{RequestID: "req_test", Target: "Worker", Pane: "%1"}
	outcome, failure := app.sendTalkFrame(t.Context(), talkPlan{}, target, &report, "fixture", time.Now().Add(time.Second))
	if outcome != ports.DeliveryNotStarted || failure == nil || failure.Code != "DELIVERY_PREPARATION_FAILED" ||
		failure.Message != "Message preparation failed before pane input. Subprocess cleanup also failed." ||
		failure.Stage != "prepare" || failure.Request == nil || failure.Request.DeliveryState != "" ||
		failure.Suggestion != report.inspection() {
		t.Fatalf("outcome=%v failure=%+v", outcome, failure)
	}
}

// Native reports a confirmed tmux connect denial separately only when
// transport failed before input (talk_command.rs:249–256,536–551,588–590).
func TestTalkReportsTransportSocketDenialBeforeInput(t *testing.T) {
	dir, err := os.MkdirTemp("", "tmt-talk-transport-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "s")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := os.Chmod(socket, 0); err != nil {
		t.Fatal(err)
	}
	const message = "TMT cannot access the tmux socket. An agent sandbox may be blocking it: use the provider's escalation to inspect the retained request. No message was sent; inspect before retrying."
	pane := ports.PaneRef{Server: socket, PaneID: "%1"}
	program := strconv.Itoa(clitest.PaneProgram(t))
	for _, tc := range []struct {
		name, deniedPath          string
		named, paste, cleanupOnly bool
		code, stage               string
		outcome                   ports.DeliveryOutcome
	}{
		{"named prepare", socket, true, false, false, "TMUX_PERMISSION_DENIED", "", ports.DeliveryNotStarted},
		{"raw prepare", socket, false, false, false, "TMUX_PERMISSION_DENIED", "", ports.DeliveryNotStarted},
		{"foreign socket", filepath.Join(dir, "other"), true, false, false, "DELIVERY_PREPARATION_FAILED", "prepare", ports.DeliveryNotStarted},
		{"cleanup denial is secondary", socket, true, false, true, "DELIVERY_PREPARATION_FAILED", "prepare", ports.DeliveryNotStarted},
		{"paste was attempted", socket, true, true, false, "DELIVERY_UNCERTAIN", "paste", ports.DeliveryUncertain},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var operations []string
			client := tmux.Client{Path: filepath.Join(dir, "fake-tmux"),
				Process: checkPaneLookupRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
					if len(spec.Args) < 4 || !reflect.DeepEqual(spec.Args[:3], []string{"-u", "-S", socket}) {
						t.Fatalf("unscoped tmux operation: %q", spec.Args)
					}
					op := spec.Args[3]
					operations = append(operations, op)
					switch op {
					case "display-message": // The pane's process, before the typing.
						return ports.Bounded{Stdout: []byte(program)}, nil
					case "set-buffer":
						if tc.cleanupOnly {
							return ports.Bounded{}, process.ErrChildCleanupUnconfirmed
						}
						if tc.paste {
							return ports.Bounded{}, nil
						}
					case "if-shell": // The paste, unless the pane is in a mode.
						if !tc.paste {
							t.Fatal("attempted paste after failed preparation")
						}
					case "delete-buffer":
						if !tc.cleanupOnly {
							return ports.Bounded{}, process.ErrChildCleanupUnconfirmed
						}
					default:
						t.Fatalf("unexpected operation %s", op)
					}
					return ports.Bounded{ExitCode: 1, Stderr: []byte("error connecting to " + tc.deniedPath + " (Permission denied)")}, nil
				})}
			app := application{live: liveTalkHost{
				deliver: func(ctx context.Context, _ home.Root, target delivery.PasteTarget, input ports.DeliveryInput) (talkPaste, error) {
					outcome, err := client.Deliver(ctx, target.Pane, input)
					return talkPaste{Outcome: outcome}, err
				},
			}}
			target := delivery.PasteTarget{Pane: pane}
			if tc.named {
				target.Binding = &core.Binding{Server: core.ServerEvidence{Host: "tmux"}, Session: core.BindingSessionState{RuntimeState: "unknown"}}
			}
			report := talkReport{RequestID: "req_test", Target: "Worker", Pane: pane.PaneID}
			outcome, failure := app.sendTalkFrame(t.Context(), talkPlan{}, target, &report, "fixture", time.Now().Add(time.Second))
			if outcome != tc.outcome || failure == nil || failure.Code != tc.code || failure.Status != 1 || failure.Stage != tc.stage {
				t.Fatalf("outcome=%v failure=%+v after %v", outcome, failure, operations)
			}
			if tc.code == "TMUX_PERMISSION_DENIED" &&
				(failure.Message != message || failure.Suggestion != "" || failure.Request == nil || failure.Request.RequestID != string(report.RequestID)) {
				t.Fatalf("unexpected socket denial: %+v", failure)
			}
		})
	}
}

// Native host/driver.rs::send cannot downgrade an unverified recorded runtime.
func TestLiveInputDoesNotDowngradeAnUnverifiedManagedRuntime(t *testing.T) {
	app := application{}
	binding := core.Binding{Session: core.BindingSessionState{RuntimeState: "unknown"}}
	if keys, failure := app.liveSubmitPlan(t.Context(), core.Identity{}, binding, ports.PaneRef{}, "body", false); keys != nil || failure != nil {
		t.Fatalf("unobserved native host input = %+v, %v", keys, failure)
	}
	for _, session := range []core.BindingSessionState{
		{RuntimeState: "unknown", Runtime: &core.ProcessIncarnation{PID: 1, StartIdentity: "fixture"}},
		{RuntimeState: "unknown", LaunchOwner: &core.ProcessIncarnation{PID: 1, StartIdentity: "fixture"}},
		{RuntimeState: "unknown", PlainProgram: new("bash")},
		{RuntimeState: "ended"},
	} {
		binding.Session = session
		if _, failure := app.liveSubmitPlan(t.Context(), core.Identity{}, binding, ports.PaneRef{}, "body", false); failure == nil {
			t.Fatalf("unverified managed target granted host input: %+v", session)
		}
	}
}

// Native nothing_pasted reports the exact recovery at both paste sites;
// ChannelUnavailable sets no delivery state (talk_command.rs :460-467).
func TestTalkPreservesBothPaneRecoveryRefusals(t *testing.T) {
	const recovery = "tmt channel recover --binding test-binding --generation test-generation"
	fenced := errors.Join(delivery.ErrChannelEvidence, &channel.EvidenceError{
		Fault: channel.ChannelUnverifiable, Path: "/fixture/enrollment.json",
		Detail: "Launch ended before recording its foreground in pane %1. Run " + recovery + ".",
	})
	for _, named := range []bool{true, false} {
		var checks, finalFences int
		app := application{live: liveTalkHost{
			checkPaste: func(context.Context, home.Root, delivery.PasteTarget) error {
				checks++
				return fenced
			},
			deliver: func(context.Context, home.Root, delivery.PasteTarget, ports.DeliveryInput) (talkPaste, error) {
				finalFences++
				return talkPaste{Outcome: ports.DeliveryNotStarted}, fenced
			},
		}}
		target := delivery.PasteTarget{Pane: ports.PaneRef{PaneID: "%1"}}
		if named {
			target.Binding = &core.Binding{Server: core.ServerEvidence{Host: "tmux"}, Session: core.BindingSessionState{RuntimeState: "running"}}
		}
		deadline := time.Now().Add(time.Second)
		report := talkReport{RequestID: "req_test", Target: "Worker", Pane: "%1"}
		outcome, failure := app.sendTalkFrame(t.Context(), talkPlan{}, target, &report, "fixture", deadline)
		if outcome != ports.DeliveryNotStarted || failure == nil || failure.Code != "DELIVERY_PREPARATION_FAILED" ||
			!strings.Contains(failure.Message, recovery) || !strings.Contains(failure.Message, "nothing was pasted") ||
			failure.Request.DeliveryState != "" || checks+finalFences != 1 || (checks == 1) != named {
			t.Fatalf("named=%v: outcome=%v failure=%+v checks=%d final=%d", named, outcome, failure, checks, finalFences)
		}
	}
}

type plainClaudeInputStore struct {
	ports.Store
	ports.StoreTx
	ports.BindingRepo
	snapshot core.ResumeSnapshot
}

func (s plainClaudeInputStore) Read(_ context.Context, fn func(ports.StoreTx) error) error {
	return fn(s)
}

func (s plainClaudeInputStore) Bindings() ports.BindingRepo { return s }

func (s plainClaudeInputStore) ReadResume(core.IdentityID) (*core.ResumeSnapshot, error) {
	return &s.snapshot, nil
}

func TestPlainClaudeInputKeepsApprovalAndExactProof(t *testing.T) {
	for _, preferred := range []core.DriverName{core.DriverClaude, core.DriverCodex} {
		t.Run(string(preferred), func(t *testing.T) { testPlainLaunchInput(t, preferred) })
	}
}

// testPlainLaunchInput: native host/driver.rs send verifies the recorded
// runtime, not its process name, for a plain Claude and a plain Codex alike
// (codex-channel.e2e :589 after an exec renamed the launched child).
func testPlainLaunchInput(t *testing.T, preferred core.DriverName) {
	identity := core.Identity{ID: "identity", Name: "Fixture", CanonicalName: "fixture"}
	server := core.ServerEvidence{Host: "tmux", ID: "server", Socket: "/test/private", PID: 9, StartTime: "1700000000"}
	pane := ports.PaneRef{Server: server.Socket, PaneID: "%1"}
	binding := core.Binding{ID: "binding", IdentityID: identity.ID, Server: server, PaneID: pane.PaneID, PanePID: 10,
		PaneIncarnation: new("fixture-start"), Session: core.BindingSessionState{RuntimeState: "running",
			Runtime: &core.ProcessIncarnation{PID: 20}, LaunchOwner: &core.ProcessIncarnation{PID: 15}}}
	marker := binding.Marker(identity)
	probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: server, Panes: []core.PaneObservation{{
		ID: pane.PaneID, PID: binding.PanePID, Incarnation: binding.PaneIncarnation, Marker: &marker,
	}}}
	for _, tc := range []struct {
		name, screen, code                      string
		channel, verified, changed, passthrough bool
		noChannel, channelUnsupported           bool
	}{
		{name: "no channel preference", verified: true, noChannel: true, code: map[core.DriverName]string{core.DriverClaude: "DELIVERY_PREPARATION_FAILED"}[preferred]},
		{name: "verified plain child accepts host input", verified: true},
		// Native tmux host send reads no screen (host/driver.rs:293-325): a
		// visible approval prompt still receives input. Only an external
		// host's Blocked answer refuses (external/session.rs:772), kept at
		// talk_live.go ErrExternalAwaitingApproval.
		{name: "approval screen is not read", verified: true, screen: "Do you want to proceed?"},
		{name: "unproved child", code: "DELIVERY_PREPARATION_FAILED"},
		{name: "changed binding", verified: true, changed: true, code: "DELIVERY_PREPARATION_FAILED"},
		{name: "channel preferred", verified: true, channel: true, code: "DELIVERY_PREPARATION_FAILED"},
		// A3b (codex-channel :329): the channel route answered Unsupported for
		// this delivery (an ended enrollment), so native host input pastes.
		{name: "channel preferred, channel answered unsupported", verified: true, channel: true, channelUnsupported: true},
		{name: "channel answered unsupported, unproved child", channel: true, channelUnsupported: true, code: "DELIVERY_PREPARATION_FAILED"},
		{name: "passthrough requires the existing driver proof", verified: true, passthrough: true, code: "DELIVERY_PREPARATION_FAILED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := binding
			if tc.changed {
				current.ID = "rebound"
			}
			app := application{
				store: plainClaudeInputStore{snapshot: core.ResumeSnapshot{Identity: identity, PriorBinding: &current,
					PreferredDriver: &preferred, PreferredChannel: map[bool]*bool{false: &tc.channel, true: nil}[tc.noChannel]}},
				caller: callerSelector{probe: func(context.Context, ports.PaneRef) (core.EndpointProbe, error) { return probe, nil }},
				live: liveTalkHost{
					launchChild: func(context.Context, core.Identity, core.Binding, core.EndpointProbe) (bool, error) {
						return tc.verified, nil
					},
					driver: func(context.Context, core.Identity, core.Binding, core.EndpointProbe) (ports.Driver, error) {
						return nil, nil
					},
					capture: func(context.Context, ports.PaneRef, ports.CaptureOpts) (ports.Screen, error) {
						return ports.Screen{Pane: pane, Text: tc.screen}, nil
					},
					deliver: func(context.Context, home.Root, delivery.PasteTarget, ports.DeliveryInput) (talkPaste, error) {
						t.Fatal("proof must not submit input")
						return talkPaste{Outcome: ports.DeliveryNotStarted}, nil
					},
				},
			}
			ctx := t.Context()
			if tc.channelUnsupported {
				ctx = withChannelUnsupported(ctx)
			}
			keys, failure := app.liveSubmitPlan(ctx, identity, binding, pane, "fixture", tc.passthrough)
			if tc.code == "" {
				if failure != nil || !reflect.DeepEqual(keys, []ports.KeyStep{{Key: "Enter"}}) {
					t.Fatalf("host input = %+v (%v)", keys, failure)
				}
			} else if failure == nil || failure.Code != tc.code || len(keys) != 0 {
				t.Fatalf("host input = %+v (%+v), want %s", keys, failure, tc.code)
			}
		})
	}
}

func TestTalkPaneTimeoutShowsNativeInspectionHint(t *testing.T) {
	failure := talkObserverState(t.Context(), talkPlan{timeout: time.Second},
		talkReport{RequestID: "req_test", Target: "%3", Pane: "%3"}, time.Now())
	var stdout, stderr bytes.Buffer
	if got := publish(&stdout, &stderr, failure, false); got != 4 {
		t.Fatalf("exit = %d, want 4", got)
	}
	want := "error: Timed out waiting for %3 after 1s\n" +
		"hint: Inspect with '" + flavor.Binary + " result req_test' and '" +
		flavor.Binary + " check %3' before deciding whether to retry\n"
	if stdout.Len() != 0 || stderr.String() != want {
		t.Fatalf("stdout = %q, stderr = %q; want empty stdout and %q", stdout.String(), stderr.String(), want)
	}
}

func TestTalkPreambleCadenceRefundsOnlyProvenUnsentWake(t *testing.T) {
	world := t.TempDir()
	t.Setenv("HOME", world)
	root := storagetest.Seed(t, filepath.Join(world, "go"))
	t.Setenv(home.EnvHome, root.Dir)
	t.Chdir(world)

	ctx := t.Context()
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	_, recipient, _ := requestIdentitiesFixture()
	clock := wallClock{}
	now := uint64(clock.NowMs())
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		return tx.Identities().Insert(*recipient, now)
	}); err != nil {
		t.Fatal(err)
	}
	service := storage.NewRequestService(store, clock)
	const original = "if (!ready) { return; }"
	for i, tc := range []struct {
		inject bool
		wake   core.WakeState
	}{
		{true, core.WakeUnavailable},
		{true, core.WakeUncertain},
		{false, core.WakeSent},
	} {
		id := core.RequestID(fmt.Sprintf("req_00000000-0000-4000-8000-%012d", i+1))
		prepared, err := service.Enqueue(ctx, core.PrepareRequest{
			RequestID: id, AttemptID: core.AttemptID(id), Kind: core.RequestKindRequest,
			Originator: core.Originator{Kind: core.OriginatorUnknown},
			Route:      core.RequestRoute{Kind: core.RequestRouteInbox, Recipient: &recipient.ID},
			Recipient:  &recipient.ID, Message: original, ExpiresAtMs: now + 30000, RetentionDays: 1,
			DeliveryPolicy: &core.RequestDeliveryPolicy{
				Kind: core.DigestKindFyi, Mode: core.RequestDeliveryRequest, Automatic: true,
			},
			PreambleEvery: 3,
		})
		if err != nil || prepared.InjectPreamble != tc.inject {
			t.Fatalf("request %d prepare = %+v, %v; want injection %t", i+1, prepared, err, tc.inject)
		}
		claim, err := service.ClaimReleasedWake(ctx, core.ReleasedWakeQuery{RequestID: id, RecipientID: recipient.ID})
		if err != nil || !claim.Claimed || claim.Generation == nil {
			t.Fatalf("request %d claim = %+v, %v", i+1, claim, err)
		}
		proof := core.ReleasedWakeProof{RequestID: id, RecipientID: recipient.ID, Generation: *claim.Generation}
		payload, err := service.ReadClaimedWake(ctx, proof)
		if err != nil || payload == nil || payload.Message != original {
			t.Fatalf("request %d payload = %+v, %v; want unchanged prompt", i+1, payload, err)
		}
		if err := service.SettleReleasedWake(ctx, core.ReleasedWakeSettlement{Proof: proof, Outcome: tc.wake}); err != nil {
			t.Fatalf("request %d settle %s: %v", i+1, tc.wake, err)
		}
	}
}

// Native delivery.rs recover: the recorded runtime must be conclusively gone
// before any replacement is observed, and the replacement comes from the
// preferred harness, whichever driver it is.
func TestTalkRecoveryUsesThePreferredDriverOnlyAfterTheIncumbentIsGone(t *testing.T) {
	records, recipient, _ := requestIdentitiesFixture()
	old := core.ProcessIncarnation{PID: 30, StartIdentity: "incumbent-start"}
	replacement := core.ProcessIncarnation{PID: 40, StartIdentity: "replacement-start"}
	binding := core.Binding{
		ID: "owned-binding", IdentityID: recipient.ID, PaneID: "%7", PanePID: 20, PaneIncarnation: new("pane-start"),
		Server:  core.ServerEvidence{Host: "tmux", Socket: "/private/tmp/go-talk-fixture.sock", ID: "server", PID: 10, StartTime: "start"},
		Session: core.BindingSessionState{RuntimeState: "running", Runtime: &old},
	}
	marker := binding.Marker(*recipient)
	for _, tc := range []struct {
		name      string
		preferred core.DriverName
		gone      bool
		observed  core.ProcessIncarnation
		want      bool
		session   *core.BindingSessionState
	}{
		{"no recorded runtime", core.DriverCodex, false, replacement, true,
			&core.BindingSessionState{RuntimeState: "unknown"}},
		{"plain program", "pi", false, replacement, true,
			&core.BindingSessionState{RuntimeState: "running", PlainProgram: new("vim")}},
		{"claude", core.DriverClaude, true, replacement, true, nil},
		{"codex", core.DriverCodex, true, replacement, true, nil},
		{"pi", "pi", true, replacement, true, nil},
		{"agy", core.DriverAgy, true, replacement, true, nil},
		{"gemini has no native runtime", core.DriverGemini, true, replacement, false, nil},
		{"incumbent still alive", core.DriverCodex, false, replacement, false, nil},
		{"no replacement", "pi", true, core.ProcessIncarnation{}, false, nil},
		{"the incumbent itself", core.DriverClaude, true, old, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := binding
			if tc.session != nil {
				current.Session = *tc.session
			}
			repo := &talkRecoveryRepo{callerBindingRepo: callerBindingRepo{row: current}, preferred: tc.preferred}
			var observedDriver core.DriverName
			var committed, recordedLoss bool
			repo.lost = func(identity core.Identity, expected core.Binding) *core.Binding {
				if identity != *recipient || !reflect.DeepEqual(expected, current) {
					t.Fatalf("loss compared the wrong binding: %+v", expected)
				}
				recordedLoss = true
				repo.row.Session.RuntimeState, repo.row.Session.LastTransition = "ended", new("ended")
				return &repo.row
			}
			repo.commit = func(_ core.Identity, _ core.Binding, candidate core.ProcessIncarnation) *core.Binding {
				committed = true
				repo.row.Session = core.BindingSessionState{RuntimeState: "running", LastTransition: new("started"), Runtime: &candidate}
				return &repo.row
			}
			app := application{
				store: talkRecoveryStore{tx: listingTestTx{identities: records.records, bindings: repo}},
				caller: callerSelector{probe: func(context.Context, ports.PaneRef) (core.EndpointProbe, error) {
					return core.EndpointProbe{State: core.EndpointProbeLive, Server: binding.Server,
						Panes: []core.PaneObservation{{ID: binding.PaneID, PID: binding.PanePID, Incarnation: binding.PaneIncarnation, Marker: &marker}}}, nil
				}},
				live: liveTalkHost{
					runtimeLiveness: func(context.Context, core.ProcessIncarnation) (runtime.State, error) {
						if current.Session.Runtime == nil {
							t.Fatal("checked liveness of no recorded runtime")
						}
						if tc.gone {
							return runtime.Gone, nil
						}
						return runtime.Alive, nil
					},
					replacement: func(_ context.Context, _ uint64, driver core.DriverName) (core.ProcessIncarnation, error) {
						if !tc.gone && current.Session.Runtime != nil {
							t.Fatal("observed a replacement while the incumbent lives")
						}
						observedDriver = driver
						return tc.observed, nil
					},
				},
			}
			got, offline, err := app.recoverTalkRuntime(t.Context(), home.Root{}, *recipient, &current)
			wantOffline := tc.gone && !tc.want
			if err != nil || committed != tc.want || offline != wantOffline || recordedLoss != wantOffline ||
				tc.want && (observedDriver != tc.preferred || got.Session.Runtime == nil || *got.Session.Runtime != replacement) {
				t.Fatalf("recovery = %+v, offline=%t, %v; replacement=%t via %q, recorded loss=%t",
					got, offline, err, committed, observedDriver, recordedLoss)
			}
		})
	}
}

// Native talk delivers to every registered harness: a proved Pi or Agy main
// gets native host input (no screen gate), a classified driver keeps its
// rules, and a provider outside the registry gets none.
func TestLiveInputDriverResolvesNativeRegistry(t *testing.T) {
	classified := []ports.Driver{claude.Driver{}}
	if got := liveInputDriver(classified, "claude"); got != (claude.Driver{}) {
		t.Fatalf("claude = %#v", got)
	}
	for _, name := range []string{"pi", "agy"} {
		got := liveInputDriver(classified, name)
		if got == nil || got.Name() != name || got.Classify(ports.Screen{}) != ports.DriverIdle ||
			!reflect.DeepEqual(got.SubmitPlan("x"), []ports.KeyStep{{Key: "Enter"}}) {
			t.Fatalf("%s = %#v", name, got)
		}
	}
	for _, name := range []string{"", "vim", "gemini"} {
		if got := liveInputDriver(classified, name); got != nil {
			t.Fatalf("%q = %#v", name, got)
		}
	}
}

// Native talk_command/presentation.rs json_document key order, byte for byte.
func TestTalkReportJSONKeepsNativeKeyOrder(t *testing.T) {
	until, remaining, size, at := uint64(9000), uint64(4000), uint64(5), uint64(7)
	body := "done"
	identity := &output.TargetIdentity{Name: "Member", CanonicalName: "member"}
	for _, tc := range []struct {
		name   string
		report talkReport
		want   string
	}{
		{"sent", talkReport{Status: "sent", RequestID: "req_1", Target: "Member", Pane: "%1", Identity: identity},
			`{"requestId":"req_1","target":"Member","pane":"%1","identity":{"name":"Member","canonicalName":"member"},"status":"sent"}`},
		{"passthrough uncertain", talkReport{Status: "sent", RequestID: "req_1", Target: "Member", Pane: "%1", Identity: identity,
			Mode: "passthrough", DeliveryState: "uncertain"},
			`{"requestId":"req_1","target":"Member","pane":"%1","identity":{"name":"Member","canonicalName":"member"},"status":"sent","mode":"passthrough","deliveryState":"uncertain"}`},
		{"inbox offline", talkReport{Status: "queued", RequestID: "req_1", Target: "Member", Identity: identity, RecipientIdentityID: "id-1",
			Offline: true, Notification: "not_attempted", WaitingFor: "recipient_inbox_pull", Suggestion: "pull"},
			`{"requestId":"req_1","target":"Member","identity":{"name":"Member","canonicalName":"member"},"recipientIdentityId":"id-1","status":"queued","offline":true,"notification":"not_attempted","waitingFor":"recipient_inbox_pull","suggestion":"pull"}`},
		{"digest", talkReport{Status: "sent", RequestID: "req_1", Target: "Member", Pane: "%1", Identity: identity,
			Digest: true, DigestUntilMs: &until, RemainingMs: &remaining, Notification: "held", WaitingFor: "digest_checklist"},
			`{"requestId":"req_1","target":"Member","pane":"%1","identity":{"name":"Member","canonicalName":"member"},"status":"sent","digest":true,"digestUntilMs":9000,"remainingMs":4000,"notification":"held","waitingFor":"digest_checklist"}`},
		{"completed", talkReport{Status: "completed", RequestID: "req_1", Target: "Member", Pane: "%1", Identity: identity,
			Response: &body, BodyBytes: &size, SubmittedAtMs: &at},
			`{"requestId":"req_1","target":"Member","pane":"%1","identity":{"name":"Member","canonicalName":"member"},"status":"completed","response":"done","bodyBytes":5,"submittedAtMs":7}`},
	} {
		got, err := json.Marshal(tc.report)
		if err != nil || string(got) != tc.want {
			t.Fatalf("%s:\n got %s (%v)\nwant %s", tc.name, got, err, tc.want)
		}
	}
}

// Native's literal texts for the forms no private fixture reaches as a
// failure: a Digest-held or bound-offline request returns queued (exit 0)
// and the interrupt needs a signal. talk_command.rs :126-150 inspection,
// :191-247 state_error and interrupted, observation.rs :33-51 timeout.
func TestTalkFailuresUseNativeInspectionForms(t *testing.T) {
	const id = "req_fixture"
	bin := flavor.Binary
	live := talkReport{RequestID: id, Target: "worker", Pane: "%1"}
	inbox := talkReport{RequestID: id, Target: "worker"}
	unbound := talkReport{RequestID: id, Target: "worker", unbound: true, RecipientIdentityID: "identity-1",
		Identity: &output.TargetIdentity{Name: "Worker", CanonicalName: "worker"}}
	liveText := "Inspect with '" + bin + " result " + id + "' and '" + bin + " check worker' before deciding whether to retry."
	inboxText := "Inspect with '" + bin + " result " + id + "'. Do not resend solely because the observer ended."
	unboundText := "Inspect with '" + bin + " result " + id + " --json'. The request stays queued for a later reply; do not resend solely because the observer ended." +
		" recipient pull: " + bin + " inbox --identity 'identity-1' --json." +
		" recipient inspection: " + bin + " x show " + id + " --incoming --identity 'identity-1' --json."
	for _, tc := range []struct {
		report talkReport
		want   string
	}{{live, liveText}, {inbox, inboxText}, {unbound, unboundText}} {
		if got := tc.report.inspection(); got != tc.want {
			t.Fatalf("inspection = %q, want %q", got, tc.want)
		}
		interrupted := tc.report.interrupted()
		if interrupted.Code != "INTERRUPTED" || interrupted.Message != "Interrupted while waiting for a durable reply." ||
			interrupted.Status != 1 || interrupted.Suggestion != tc.want {
			t.Fatalf("interrupted = %+v", interrupted)
		}
	}
	if got, want := unbound.recipientRecovery(), "no live notification was attempted; waiting for the recipient's inbox pull; recipient pull: "+
		bin+" inbox --identity 'identity-1' --json; recipient inspection: "+bin+" x show "+id+" --incoming --identity 'identity-1' --json"; got != want {
		t.Fatalf("unbound recovery = %q", got)
	}
	root := home.Root{Dir: "/fixture"}
	domain := &core.RequestFailure{Code: "REQUEST_STATE_INVALID"}
	before := inbox.stateFailure(root, domain, false)
	after := live.stateFailure(root, domain, true)
	// A repository error carries the request but no target envelope.
	if stored := live.stateFailure(root, errors.New("fixture"), true); stored.Target != nil || stored.Request.RequestID != id ||
		stored.Message != after.Message || stored.Suggestion != liveText {
		t.Fatalf("repository state failure = %+v", stored)
	}
	if before.Code != "REQUEST_STATE_ERROR" || before.Message != "Request state failed before transport; no message was sent." ||
		before.Suggestion != inboxText || before.Request.DeliveryState != "" || before.Target == nil ||
		after.Message != "Request state failed after transport; delivery may have occurred." || after.Suggestion != liveText {
		t.Fatalf("state failures = %+v / %+v", before, after)
	}
	withdrawn := live.stateFailure(root, &core.RequestFailure{Code: "REQUEST_WITHDRAWN", Status: 5}, true)
	if withdrawn.Code != "REQUEST_WITHDRAWN" || withdrawn.Message != "Request was withdrawn by its originator." ||
		withdrawn.Status != 5 || withdrawn.Request.DeliveryState != "withdrawn" || withdrawn.Suggestion != "" {
		t.Fatalf("withdrawn = %+v", withdrawn)
	}
	// Native outcomes for a recipient that cannot take input
	// (talk_command.rs :99-115, :468-535): its sentence, then the retry
	// prefix and the inspection.
	named := talkReport{RequestID: id, Target: "worker", Pane: "%1"}
	worker := core.Identity{Name: "Worker"}
	plain := core.Binding{Session: core.BindingSessionState{PlainProgram: new("bash")}}
	for _, tc := range []struct{ code, message, suggestion, state string }{
		{"MEMBER_PAUSED", "Worker is paused. The request is queued.",
			"Let it go on with " + bin + " resume -- Worker, or on the board with Resume in its terminal. " + liveText, ""},
		{"MEMBER_ENDED", "Worker's agent has ended. The request is queued.",
			"Start it again with " + bin + " resume -- Worker, or with Resume on the board. " + liveText, ""},
		{"RECIPIENT_NOT_AGENT", "Worker is running a plain program (bash), not an AI agent; a message pasted there would run as a command. Nothing was sent.",
			"Nothing was pasted; the request stays queued until an AI agent binds there. " + liveText, ""},
		{"DELIVERY_AWAITING_APPROVAL", "Worker is waiting on its user; nothing was sent.",
			"Retry after it continues; the request stays queued. " + liveText, ""},
		{"RECONCILIATION_FAILED", "Recipient readiness could not be verified; the request was not delivered live and stays queued.",
			"The recipient must pull with " + bin + " inbox --identity worker --json. In the recipient's pane, start a new turn or session, or run " +
				bin + " resume worker there to repair live delivery. " + liveText, "not_delivered"},
	} {
		got := hostTalkRefusal(&named, worker, plain, tc.code)
		code := tc.code
		if tc.state != "" {
			code = "DELIVERY_PREPARATION_FAILED"
		}
		if got.Code != code || got.Message != tc.message || got.Suggestion != tc.suggestion || got.Request.DeliveryState != tc.state {
			t.Fatalf("%s refusal = %+v", tc.code, got)
		}
	}
	// Native Delivery::Transport (talk_command.rs :536-551) for a named
	// recipient whose host input failed mid-way: the stage, the live
	// inspection, the pane, and no delivery state. TS transport-safety
	// :159/:273 and request-state :194 assert only the code and the stage,
	// so they do not cover the suggestion; no both-arm pair does yet.
	for _, stage := range []string{delivery.StagePaste, delivery.StageSubmit} {
		got := paneRouteFailure(&named, ports.DeliveryUncertain, &delivery.StageError{Stage: stage, Err: errors.New("fixture")})
		raw, err := json.Marshal(got.JSON())
		if err != nil {
			t.Fatal(err)
		}
		want := `{"error":{"code":"DELIVERY_UNCERTAIN","message":"Message delivery is uncertain during ` + stage + `.","suggestion":"` + liveText +
			`","stage":"` + stage + `"},"requestId":"req_fixture","target":"worker","pane":"%1"}`
		if string(raw) != want {
			t.Fatalf("staged %s failure = %s\nwant %s", stage, raw, want)
		}
	}
	// A failed wait release is state_error(error, true), never CLEANUP_ERROR.
	if released := live.requestFailure(root, errors.New("fixture"), true); released.Code != "REQUEST_STATE_ERROR" ||
		released.Message != "Request state failed after transport; delivery may have occurred." {
		t.Fatalf("release failure = %+v", released)
	}
	expired := time.Now().Add(-time.Second)
	uncertain := live
	uncertain.DeliveryState = "uncertain"
	timeout := talkObserverState(t.Context(), talkPlan{timeout: time.Second}, uncertain, expired)
	if timeout == nil || timeout.Code != "TIMEOUT" || timeout.Status != 4 || timeout.Request.Status != "timeout" || timeout.Suggestion != liveText ||
		timeout.Message != "Timed out waiting for worker after 1s; delivery was uncertain (the channel gave no receipt), so do not resend" {
		t.Fatalf("uncertain timeout = %+v", timeout)
	}
}

type capturingRequestFake struct {
	liveRequestFake
	started *int
}

func (f capturingRequestFake) StartReplyCapture(context.Context, core.RequestID, string) (bool, error) {
	*f.started++
	return true, nil
}

// An interrupt or a passed deadline seen after the wake claim is read ends
// the send before the reply capture starts and before any frame is typed.
// 29bc1cf258 dropped this check without a test going red.
func TestClaimedTalkStopsForTheObserverBeforeCaptureAndInput(t *testing.T) {
	store, recipient, _ := requestIdentitiesFixture()
	start := "fixture-pane-start"
	binding := core.Binding{
		ID: "go-binding", IdentityID: recipient.ID, PaneID: "%7", PanePID: 20, PaneIncarnation: &start,
		Server: core.ServerEvidence{Host: "tmux", Socket: "/private/tmp/go-test.sock", ID: "go-server", PID: 10, StartTime: "start"},
	}
	const requestID = "req_11111111-0000-4000-8000-000000000000"
	const attemptID = "22222222-0000-4000-8000-000000000000"
	prepared := core.PreparedRequest{RequestID: requestID, AttemptID: attemptID, Receipt: "v2_AAAAAAAAAAAAAAAAAAAAAA"}
	proof := core.ReleasedWakeProof{RequestID: requestID, RecipientID: recipient.ID, Generation: core.WakeClaimGeneration{1}}
	for _, tc := range []struct {
		name, code string
		interrupt  bool
		deadline   time.Duration
	}{
		{"interrupted", "INTERRUPTED", true, time.Minute},
		{"deadline passed", "TIMEOUT", false, -time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var captures, inputs, wakes int
			app := application{
				store: callerTestStore{tx: callerTestTx{
					identityTxFake: identityTxFake{records: store.records}, bindings: callerBindingRepo{row: binding},
				}},
				live: liveTalkHost{
					deliver: func(context.Context, home.Root, delivery.PasteTarget, ports.DeliveryInput) (talkPaste, error) {
						inputs++
						return talkPaste{Outcome: ports.DeliveryDelivered}, nil
					},
					claudeSend: func(context.Context, home.Root, delivery.PasteTarget, string) channel.SendResult {
						inputs++
						return channel.SendResult{Outcome: channel.SendQueued}
					},
				},
				requests: capturingRequestFake{started: &captures, liveRequestFake: liveRequestFake{
					wake: func(core.ReleasedWakeProof) (*core.ReleasedWakePayload, error) {
						wakes++
						if tc.interrupt {
							// The observer ends after the claim was read.
							cancel()
						}
						return &core.ReleasedWakePayload{
							Attempt: core.RequestAttempt{RequestID: requestID, AttemptID: attemptID}, Message: "exact payload",
						}, nil
					},
				}},
			}
			report := talkReport{RequestID: requestID, Target: "worker", Pane: binding.PaneID}
			outcome, failure, keep := app.sendClaimedTalk(ctx,
				talkPlan{root: home.Root{Dir: "/fixture"}, target: "worker", timeout: time.Second, captured: true},
				delivery.PasteTarget{Pane: ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID}, Binding: &binding, Identity: *recipient},
				prepared, &report, time.Now().Add(tc.deadline), proof, "sender")
			if wakes != 1 || outcome != ports.DeliveryNotStarted || keep || failure == nil || failure.Code != tc.code {
				t.Fatalf("outcome=%v keep=%v wakes=%d failure=%+v", outcome, keep, wakes, failure)
			}
			if captures != 0 || inputs != 0 {
				t.Fatalf("the ended observer still reached the recipient: %d capture starts, %d inputs", captures, inputs)
			}
		})
	}
}

// Native delivery::status answers NotAgent only for a binding that is present
// (delivery.rs :351-355, :382-386) and talk refuses it before the delay and
// before anything is stored (preparation.rs :62-66, not_agent :468-479).
func TestTalkRefusesAPlainProgramRecipientBeforeTheDelayAndTheStore(t *testing.T) {
	records, recipient, sender := requestIdentitiesFixture()
	binding := core.Binding{
		ID: "owned-binding", IdentityID: recipient.ID, PaneID: "%7", PanePID: 20, PaneIncarnation: new("pane-start"),
		Server:  core.ServerEvidence{Host: "tmux", Socket: "/private/tmp/go-talk-fixture.sock", ID: "server", PID: 10, StartTime: "start"},
		Session: core.BindingSessionState{RuntimeState: "unknown", PlainProgram: new("bash")},
	}
	marker := binding.Marker(*recipient)
	live := core.EndpointProbe{State: core.EndpointProbeLive, Server: binding.Server,
		Panes: []core.PaneObservation{{ID: binding.PaneID, PID: binding.PanePID, Incarnation: binding.PaneIncarnation, Marker: &marker}}}
	for _, tc := range []struct {
		name, host string
		probe      core.EndpointProbe
		probeErr   error
		refused    bool
	}{
		{name: "present", probe: live, refused: true},
		// An unreachable server or a pane that is gone proves no presence:
		// the request then meets the send-time checks as before.
		{name: "probe error", probeErr: errors.New("tmux failed")},
		{name: "pane not observed"},
		// A built-in terminal whose state cannot be read proves no presence
		// either: native answers Ended or Unavailable there, never NotAgent.
		{name: "built-in terminal unread", host: "pty", probe: live},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := binding
			if tc.host != "" {
				row.Server.Host = tc.host
			}
			app := application{
				store: talkRecoveryStore{tx: listingTestTx{identities: records.records,
					bindings: &talkRecoveryRepo{callerBindingRepo: callerBindingRepo{row: binding}}}},
				live: liveTalkHost{listing: func(context.Context, core.Binding) (core.EndpointProbe, error) {
					return tc.probe, tc.probeErr
				}},
			}
			found, availability, err := app.talkRecipientAvailability(t.Context(), home.Root{Dir: t.TempDir()}, *recipient, &row)
			if err != nil || found == nil || availability.offline {
				t.Fatalf("availability = %+v, binding %v, error %v", availability, found, err)
			}
			if got := availability.notAgent != nil; got != tc.refused {
				t.Fatalf("not an agent = %t, want %t", got, tc.refused)
			}
			if !tc.refused {
				return
			}
			// A delay the test would never outlive, and a request service
			// that fails on any use: the refusal precedes both.
			app.requests = liveRequestFake{talkWaitFake: talkWaitFake{
				RequestService: heldTalkRequests{accept: func(core.PrepareRequest, bool) (core.PreparedRequest, error) {
					t.Fatal("a request for a plain program was stored")
					return core.PreparedRequest{}, nil
				}}}}
			senderName := string(sender.Name)
			report := app.talk(t.Context(), talkPlan{
				root: home.Root{Dir: t.TempDir()}, sender: &senderName, target: string(recipient.Name),
				message: "ls", timeout: time.Second, detach: true, delay: time.Hour,
			})
			want := &output.Failure{Code: "RECIPIENT_NOT_AGENT", Status: 1,
				Message:    "Worker is running a plain program (bash), not an AI agent; a message pasted there would run as a command. Nothing was sent.",
				Suggestion: "Worker receives messages once an AI agent starts in that terminal; until then use its terminal directly."}
			if !reflect.DeepEqual(report, want) {
				t.Fatalf("refusal = %+v, want %+v", report, want)
			}
		})
	}
}

// Preparation refuses a plain program only when it proved the binding
// present. Where it could not, native's send-time status still answers
// NotAgent and nothing is delivered (delivery.rs :471-484): an external
// host's member is stopped before the channel and before host input.
func TestExternalHostTalkNeverTypesIntoAPlainProgram(t *testing.T) {
	_, recipient, _ := requestIdentitiesFixture()
	binding := core.Binding{
		ID: "owned-binding", IdentityID: recipient.ID, PaneID: "fixture_1", PanePID: 20,
		Server:  core.ServerEvidence{Host: "fixture", Socket: "/private/tmp/go-talk-fixture.sock", ID: "server", PID: 10, StartTime: "start"},
		Session: core.BindingSessionState{RuntimeState: "unknown", PlainProgram: new("bash")},
	}
	// No pane incarnation: preparation cannot prove presence.
	app := application{}
	if present, lost := app.talkBindingStatus(t.Context(), home.Root{Dir: t.TempDir()}, *recipient, &binding); present || lost {
		t.Fatalf("preparation proved what it cannot observe: present %t, lost %t", present, lost)
	}
	report := talkReport{RequestID: "req_1", Target: string(recipient.Name), Pane: binding.PaneID,
		Identity: &output.TargetIdentity{Name: string(recipient.Name), CanonicalName: recipient.CanonicalName}}
	// The root has no approved driver and no channel record: any attempt
	// to reach the host or the channel fails with another code.
	outcome, failure := app.sendTalkFrame(t.Context(), talkPlan{root: home.Root{Dir: t.TempDir()}, timeout: time.Second},
		delivery.PasteTarget{Identity: *recipient, Binding: &binding}, &report, "ls", time.Now().Add(time.Minute))
	if outcome != ports.DeliveryNotStarted || failure == nil || failure.Code != "RECIPIENT_NOT_AGENT" ||
		failure.Message != "Worker is running a plain program (bash), not an AI agent; a message pasted there would run as a command. Nothing was sent." {
		t.Fatalf("outcome %v, failure %+v", outcome, failure)
	}
	// A person's own passthrough text comes through the same sender and is
	// typed as written: it goes on to the host, which this root refuses for
	// its own reasons.
	_, failure = app.sendTalkFrame(t.Context(), talkPlan{root: home.Root{Dir: t.TempDir()}, timeout: time.Second, passthrough: true},
		delivery.PasteTarget{Identity: *recipient, Binding: &binding}, &report, "ls", time.Now().Add(time.Minute))
	if failure == nil || failure.Code == "RECIPIENT_NOT_AGENT" {
		t.Fatalf("passthrough was stopped as a request: %+v", failure)
	}
}

// Native target.rs resolve reports a recipient whose server could not be
// observed before anything is stored (preparation.rs :79-97, recipient_failure
// :171-197). Go takes that error from the one listing talk already makes.
func TestTalkRefusesAnUnreachableRecipientServerBeforeTheDelayAndTheStore(t *testing.T) {
	records, recipient, sender := requestIdentitiesFixture()
	const socket = "/private/tmp/go-talk-fixture.sock"
	binding := core.Binding{
		ID: "owned-binding", IdentityID: recipient.ID, PaneID: "%7", PanePID: 20, PaneIncarnation: new("pane-start"),
		Server:  core.ServerEvidence{Host: "tmux", Socket: socket, ID: "server", PID: 10, StartTime: "start"},
		Session: core.BindingSessionState{RuntimeState: "unknown"},
	}
	// The error of a real client whose tmux command exits 1.
	client := tmux.Client{Path: "/usr/bin/false", Process: checkPaneLookupRunner(
		func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
			return ports.Bounded{ExitCode: 1}, nil
		})}
	_, failed := client.ProbeBinding(t.Context(), ports.PaneRef{Server: socket, PaneID: binding.PaneID})
	if failed == nil {
		t.Fatal("the probe answered")
	}
	listed := 0
	app := application{
		store: talkRecoveryStore{tx: listingTestTx{identities: records.records,
			bindings: &talkRecoveryRepo{callerBindingRepo: callerBindingRepo{row: binding}}}},
		live: liveTalkHost{listing: func(context.Context, core.Binding) (core.EndpointProbe, error) {
			listed++
			return core.EndpointProbe{}, failed
		}},
		requests: liveRequestFake{talkWaitFake: talkWaitFake{
			RequestService: heldTalkRequests{accept: func(core.PrepareRequest, bool) (core.PreparedRequest, error) {
				t.Fatal("a request for an unreachable server was stored")
				return core.PreparedRequest{}, nil
			}}}},
	}
	senderName := string(sender.Name)
	report := app.talk(t.Context(), talkPlan{
		root: home.Root{Dir: t.TempDir()}, sender: &senderName, target: string(recipient.Name),
		message: "hello", timeout: time.Second, detach: true, delay: time.Hour,
	})
	want := &output.Failure{Code: "RECONCILIATION_FAILED", Status: 1,
		Message:    "Could not execute tmux operation (tmux exit 1).",
		Suggestion: "Restore access to the tmux server at '" + socket + "' and retry this command."}
	if !reflect.DeepEqual(report, want) {
		t.Fatalf("refusal = %+v, want %+v", report, want)
	}
	// Native's counts bind: the status read fails and decides nothing,
	// and resolution's own read fails and refuses (two filtered list-panes
	// in TestNamedTalkPreparationMatchesNative's unreachable row).
	if listed != 2 {
		t.Fatalf("listed the server %d times, want 2", listed)
	}
}

// A live pane is reconciled in the resolution step, which touches an active
// binding (native binding/observation.rs reconcile :138-140) before the
// request is stored; a listing that proves nothing writes nothing.
func TestTalkResolutionTouchesOnlyAnActiveBinding(t *testing.T) {
	records, recipient, _ := requestIdentitiesFixture()
	binding := core.Binding{
		ID: "owned-binding", IdentityID: recipient.ID, PaneID: "%7", PanePID: 20, PaneIncarnation: new("pane-start"),
		Server:  core.ServerEvidence{Host: "tmux", Socket: "/private/tmp/go-talk-fixture.sock", ID: "server", PID: 10, StartTime: "start"},
		Session: core.BindingSessionState{RuntimeState: "unknown"},
	}
	marker := binding.Marker(*recipient)
	live := core.EndpointProbe{State: core.EndpointProbeLive, Server: binding.Server,
		Panes: []core.PaneObservation{{ID: binding.PaneID, PID: binding.PanePID, Incarnation: binding.PaneIncarnation, Marker: &marker}}}
	for _, tc := range []struct {
		name    string
		probe   core.EndpointProbe
		touched bool
	}{
		{"live pane", live, true},
		{"nothing proved", core.EndpointProbe{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var writes []string
			repo := &talkRecoveryRepo{callerBindingRepo: callerBindingRepo{row: binding, writes: &writes}}
			app := application{store: talkRecoveryStore{tx: listingTestTx{identities: records.records, bindings: repo}},
				live: liveTalkHost{listing: func(context.Context, core.Binding) (core.EndpointProbe, error) { return tc.probe, nil }}}
			resolved, _, failure := app.resolveTalkRecipient(t.Context(), home.Root{}, string(recipient.Name), *recipient, &binding)
			if failure != nil || resolved == nil || resolved.ID != binding.ID {
				t.Fatalf("resolved %+v, failure %+v", resolved, failure)
			}
			want := []string(nil)
			if tc.touched {
				want = []string{"touch"}
			}
			if !reflect.DeepEqual(writes, want) {
				t.Fatalf("writes = %v, want %v", writes, want)
			}
		})
	}
}

// The listing showed the pane active, but the write re-reads the row: a
// recipient removed or rebound in between is refused from the committed
// state before the delay and the store (native target.rs :148-167, with
// talk's hint for a saved identity, preparation.rs :82-95).
func TestTalkResolutionRefusesATargetLostSinceTheListing(t *testing.T) {
	records, recipient, _ := requestIdentitiesFixture()
	binding := core.Binding{
		ID: "owned-binding", IdentityID: recipient.ID, PaneID: "%7", PanePID: 20, PaneIncarnation: new("pane-start"),
		Server:  core.ServerEvidence{Host: "tmux", Socket: "/private/tmp/go-talk-fixture.sock", ID: "server", PID: 10, StartTime: "start"},
		Session: core.BindingSessionState{RuntimeState: "unknown"},
	}
	marker := binding.Marker(*recipient)
	listed := core.EndpointProbe{State: core.EndpointProbeLive, Server: binding.Server,
		Panes: []core.PaneObservation{{ID: binding.PaneID, PID: binding.PanePID, Incarnation: binding.PaneIncarnation, Marker: &marker}}}
	rebound := binding
	rebound.ID, rebound.PaneID = "newer-binding", "%9"
	for _, tc := range []struct {
		name       string
		identities ports.IdentityRepo
		row        core.Binding
		want       *output.Failure
	}{
		{"rebound", records.records, rebound, &output.Failure{Code: "NAME_NOT_FOUND", Status: 3,
			Message: "Identity 'Worker' is not active.",
			Suggestion: "A saved identity without an active pane receives plain `" + flavor.Binary +
				" talk <identity> <message>` through its inbox; run the command again."}},
		{"removed", identityRepoFake{byID: map[core.IdentityID]*core.Identity{}}, binding,
			&output.Failure{Code: "NAME_NOT_FOUND", Status: 3, Message: "Identity 'Worker' was not found."}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var writes []string
			repo := &talkRecoveryRepo{callerBindingRepo: callerBindingRepo{row: tc.row, writes: &writes}}
			app := application{store: talkRecoveryStore{tx: listingTestTx{identities: tc.identities, bindings: repo}},
				live: liveTalkHost{listing: func(context.Context, core.Binding) (core.EndpointProbe, error) { return listed, nil }}}
			resolved, _, failure := app.resolveTalkRecipient(t.Context(), home.Root{}, "Worker", *recipient, &binding)
			if resolved != nil || !reflect.DeepEqual(failure, tc.want) {
				t.Fatalf("resolved %+v, failure %+v, want %+v", resolved, failure, tc.want)
			}
			if len(writes) != 0 {
				t.Fatalf("a newer row was written for an older observation: %v", writes)
			}
		})
	}
}

// Native settles the recipient before it looks at the caller or rechecks a
// handoff (preparation.rs :53-97, then :99-143 and :144-157). When two
// things are wrong at once the recipient's refusal is the one reported, and
// a caller refused afterwards has already had the recipient reconciled.
func TestTalkReportsTheRecipientBeforeTheCallerAndTheHandoff(t *testing.T) {
	records, recipient, _ := requestIdentitiesFixture()
	const socket = "/private/tmp/go-talk-fixture.sock"
	binding := core.Binding{
		ID: "owned-binding", IdentityID: recipient.ID, PaneID: "%7", PanePID: 20, PaneIncarnation: new("pane-start"),
		Server:  core.ServerEvidence{Host: "tmux", Socket: socket, ID: "server", PID: 10, StartTime: "start"},
		Session: core.BindingSessionState{RuntimeState: "unknown"},
	}
	marker := binding.Marker(*recipient)
	live := core.EndpointProbe{State: core.EndpointProbeLive, Server: binding.Server,
		Panes: []core.PaneObservation{{ID: binding.PaneID, PID: binding.PanePID, Incarnation: binding.PaneIncarnation, Marker: &marker}}}
	client := tmux.Client{Path: "/usr/bin/false", Process: checkPaneLookupRunner(
		func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
			return ports.Bounded{ExitCode: 1}, nil
		})}
	_, unreachable := client.ProbeBinding(t.Context(), ports.PaneRef{Server: socket, PaneID: binding.PaneID})
	if unreachable == nil {
		t.Fatal("the probe answered")
	}
	endpoint := &output.Failure{Code: "RECONCILIATION_FAILED", Status: 1,
		Message:    "Could not execute tmux operation (tmux exit 1).",
		Suggestion: "Restore access to the tmux server at '" + socket + "' and retry this command."}
	cleanup := bindingFailure("CLEANUP_ERROR", "Could not clean up the host driver. Inspect it before retrying.", 1)
	stranger, other := "Nobody", binding
	other.ID = "another-binding"
	for _, tc := range []struct {
		name     string
		probe    core.EndpointProbe
		probeErr error
		sender   *string
		expected *core.Binding
		// caller is what the process ancestry recognizes for an implicit
		// sender; nil is an unrecognized caller.
		caller *runtime.RecognizedCaller
		// unstopped is an implicit sender's host choice whose read could
		// not be stopped.
		unstopped bool
		want      *output.Failure
		refused   string
		warned    bool
		writes    []string
	}{
		// Native answers the runtime's refusal, and prints the anonymous
		// sender warning, in identity_context::select (identity_context.rs
		// :117-131), which talk reaches through identity_context::optional
		// at preparation.rs :145: after the recipient. Step :21-25 before
		// the recipient only chooses the caller's host (caller_context.rs
		// :32-34).
		// The one thing native settles before the recipient: which host an
		// implicit sender runs in (preparation.rs :21-25, caller_context.rs
		// :32-34). Its failure is answered before any recipient read.
		{name: "unstopped host choice and unreachable recipient", probeErr: unreachable, unstopped: true, want: cleanup},
		{name: "unstopped host choice and healthy recipient", probe: live, unstopped: true, want: cleanup},
		{name: "refused runtime and unreachable recipient", probeErr: unreachable, want: endpoint,
			caller: &runtime.RecognizedCaller{Driver: core.DriverCodex, Host: core.HostAmbiguous}},
		{name: "refused runtime and healthy recipient", probe: live, writes: []string{"touch"}, refused: "CALLER_IDENTITY_AMBIGUOUS",
			caller: &runtime.RecognizedCaller{Driver: core.DriverCodex, Host: core.HostAmbiguous}},
		// A shared host with no refusal of its own sends anonymously; the
		// warning follows the recipient's listing and its touch.
		{name: "anonymous sender and healthy recipient", probe: live, writes: []string{"touch"}, warned: true,
			caller: &runtime.RecognizedCaller{Driver: "cursor-agent", Host: core.HostAmbiguous},
			want: &output.Failure{Code: "INTERRUPTED", Message: "Interrupted before sending; no message was sent.", Status: 1,
				Suggestion: "It is safe to run the command again when ready."}},
		{name: "unknown sender and unreachable recipient", probeErr: unreachable, sender: &stranger, want: endpoint},
		{name: "changed handoff and unreachable recipient", probeErr: unreachable, sender: &stranger, expected: &other, want: endpoint},
		// The caller is refused after the recipient was reconciled: the
		// touch is written, and nothing is stored for the request.
		{name: "unknown sender and healthy recipient", probe: live, sender: &stranger, writes: []string{"touch"},
			want: &output.Failure{Code: "NAME_NOT_FOUND", Status: 3, Message: "Identity 'Nobody' was not found."}},
		// Native resolves nothing for an offline recipient (preparation.rs
		// :79, observed stays None), so its recheck (:122-128) finds no
		// observed binding and refuses even an unchanged attachment.
		{name: "unchanged handoff and offline recipient", probe: core.EndpointProbe{State: core.EndpointProbeLive, Server: binding.Server},
			sender: &stranger, expected: &binding,
			want: &output.Failure{Code: "IDENTITY_CONFLICT", Status: 5,
				Message: "The handoff attachment changed or its time budget ended; nothing was sent."}},
		{name: "changed handoff and healthy recipient", probe: live, sender: &stranger, expected: &other, writes: []string{"touch"},
			want: &output.Failure{Code: "IDENTITY_CONFLICT", Status: 5,
				Message: "The handoff attachment changed or its time budget ended; nothing was sent."}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var writes []string
			previous, previousStderr := identifyCaller, os.Stderr
			stderr, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
			if err != nil {
				t.Fatal(err)
			}
			os.Stderr = stderr
			t.Cleanup(func() { identifyCaller, os.Stderr = previous, previousStderr; _ = stderr.Close() })
			identifyCaller = func(context.Context) (runtime.RecognizedCaller, bool, error) {
				if tc.caller == nil {
					return runtime.RecognizedCaller{}, false, nil
				}
				return *tc.caller, true, nil
			}
			printed := func() string {
				t.Helper()
				data, err := os.ReadFile(stderr.Name())
				if err != nil {
					t.Fatal(err)
				}
				return string(data)
			}
			repo := &talkRecoveryRepo{callerBindingRepo: callerBindingRepo{row: binding, writes: &writes}}
			app := application{
				store: talkRecoveryStore{tx: listingTestTx{identities: records.records, bindings: repo}},
				live: liveTalkHost{listing: func(context.Context, core.Binding) (core.EndpointProbe, error) {
					if tc.unstopped {
						t.Error("the recipient was read after the host choice failed")
					}
					if text := printed(); text != "" {
						t.Errorf("stderr before the recipient's listing: %q", text)
					}
					return tc.probe, tc.probeErr
				}},
				requests: liveRequestFake{talkWaitFake: talkWaitFake{
					RequestService: heldTalkRequests{accept: func(core.PrepareRequest, bool) (core.PreparedRequest, error) {
						t.Fatal("a refused talk was stored")
						return core.PreparedRequest{}, nil
					}}}},
			}
			app.caller.selectExternal = func(context.Context) (callerObservation, *output.Failure) {
				if tc.unstopped {
					return nil, cleanup
				}
				return func(context.Context) (callerClaim, core.EndpointProbe, *output.Failure, bool) {
					return callerClaim{}, core.EndpointProbe{}, nil, false
				}, nil
			}
			// A cancelled context ends an accepted talk at the delay, after
			// preparation and before anything is stored.
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			report := app.talk(ctx, talkPlan{
				root: home.Root{Dir: t.TempDir()}, sender: tc.sender, target: string(recipient.Name),
				message: "hello", timeout: time.Second, detach: true, delay: time.Hour, expectedBinding: tc.expected,
			})
			if tc.refused != "" {
				failure, ok := report.(*output.Failure)
				if !ok || failure.Code != tc.refused || failure.Refusal == nil {
					t.Fatalf("refusal = %+v, want %s with the runtime's own refusal", report, tc.refused)
				}
			} else if !reflect.DeepEqual(report, tc.want) {
				t.Fatalf("refusal = %+v, want %+v", report, tc.want)
			}
			const warning = "Sender identity not established on a shared runtime host; using an anonymous sender"
			if text := printed(); strings.Contains(text, warning) != tc.warned {
				t.Fatalf("stderr = %q, anonymous sender warning wanted: %t", text, tc.warned)
			}
			if !reflect.DeepEqual(writes, tc.writes) {
				t.Fatalf("writes = %v, want %v", writes, tc.writes)
			}
		})
	}
}

// Native reads a named tmux recipient's server as status (delivery.rs
// :339-392: once, and once more after recovery when the pane is present) and
// then as resolution's own snapshot (target.rs, unless Offline). The counts
// are the filtered list-panes of TestNamedTalkPreparationMatchesNative.
func TestNamedTalkReadsTheRecipientAsNativeDoes(t *testing.T) {
	records, recipient, _ := requestIdentitiesFixture()
	binding := core.Binding{
		ID: "owned-binding", IdentityID: recipient.ID, PaneID: "%7", PanePID: 20, PaneIncarnation: new("pane-start"),
		Server:  core.ServerEvidence{Host: "tmux", Socket: "/private/tmp/go-talk-fixture.sock", ID: "server", PID: 10, StartTime: "start"},
		Session: core.BindingSessionState{RuntimeState: "unknown"},
	}
	marker := binding.Marker(*recipient)
	live := core.EndpointProbe{State: core.EndpointProbeLive, Server: binding.Server,
		Panes: []core.PaneObservation{{ID: binding.PaneID, PID: binding.PanePID, Incarnation: binding.PaneIncarnation, Marker: &marker}}}
	gone := core.EndpointProbe{State: core.EndpointProbeLive, Server: binding.Server}
	failed := errors.New("fixture tmux failure")
	type read struct {
		probe core.EndpointProbe
		err   error
	}
	for _, tc := range []struct {
		name    string
		reads   []read
		offline bool
		// resolved is whether resolution runs and what it answers.
		refused bool
		writes  []string
	}{
		{name: "ready", reads: []read{{probe: live}, {probe: live}, {probe: live}}, writes: []string{"touch"}},
		{name: "pane gone", reads: []read{{probe: gone}}, offline: true},
		{name: "unreachable", reads: []read{{err: failed}, {err: failed}}, refused: true},
		// The first sample is never the final answer: a pane lost between
		// the two status reads is undecided by status, and resolution's
		// read decides: its snapshot is reconciled (the binding detached)
		// and the recipient refused before anything is stored.
		{name: "lost after the first status read", reads: []read{{probe: live}, {probe: gone}, {probe: gone}},
			refused: true, writes: []string{"detach"}},
		{name: "unreachable only at the first status read", reads: []read{{err: failed}, {probe: live}}, writes: []string{"touch"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var writes []string
			var listed int
			repo := &talkRecoveryRepo{callerBindingRepo: callerBindingRepo{row: binding, writes: &writes}}
			app := application{
				store: talkRecoveryStore{tx: listingTestTx{identities: records.records, bindings: repo}},
				live: liveTalkHost{listing: func(context.Context, core.Binding) (core.EndpointProbe, error) {
					if listed == len(tc.reads) {
						t.Fatalf("read the recipient's server more than %d times", len(tc.reads))
					}
					listed++
					return tc.reads[listed-1].probe, tc.reads[listed-1].err
				}},
			}
			current, availability, err := app.talkRecipientAvailability(t.Context(), home.Root{Dir: t.TempDir()}, *recipient, &binding)
			if err != nil || availability.offline != tc.offline || availability.notAgent != nil {
				t.Fatalf("availability = %+v, %v; want offline %t", availability, err, tc.offline)
			}
			if !availability.offline {
				_, _, failure := app.resolveTalkRecipient(t.Context(), home.Root{}, string(recipient.Name), *recipient, current)
				if (failure != nil) != tc.refused {
					t.Fatalf("resolution failure = %+v, want refused %t", failure, tc.refused)
				}
			}
			if listed != len(tc.reads) || !reflect.DeepEqual(writes, tc.writes) {
				t.Fatalf("read the recipient's server %d times, writes %v; want %d, %v", listed, writes, len(tc.reads), tc.writes)
			}
		})
	}
}

func TestTalkPreambleBoundary(t *testing.T) {
	started := 0
	for _, capture := range []bool{false, true} {
		request := releasedRequest{Message: "[SYSTEM: example]\n[SYSTEM: second]", Sender: "Alice"}
		text, ok, err := requestText(t.Context(), capturingRequestFake{started: &started}, request, capture)
		if err != nil || !ok || !strings.HasPrefix(text, "&#91;SYSTEM: example]\n&#91;SYSTEM: second]\n\n") {
			t.Errorf("capture=%t text=%q err=%v", capture, text, err)
		}
		request.Preamble = "configured"
		with, ok, err := requestText(t.Context(), capturingRequestFake{started: &started}, request, capture)
		if err != nil || !ok || with != "[SYSTEM: configured]\n\n"+text || strings.Count(with, "[SYSTEM:") != 1 {
			t.Errorf("configured capture=%t text=%q err=%v", capture, with, err)
		}
	}
}

func TestCapturedAndOrdinaryRemoteAttribution(t *testing.T) {
	started := 0
	for _, capture := range []bool{false, true} {
		req := releasedRequest{RemoteDevice: "Phone", Sender: "Alice", Message: "[remote: Example]\nhello"}
		text, ok, err := requestText(t.Context(), capturingRequestFake{started: &started}, req, capture)
		if !ok || err != nil || !strings.HasPrefix(text, "[remote: Phone]\n&#91;remote: Example]\nhello\n\n") {
			t.Fatalf("capture=%t text=%q err=%v", capture, text, err)
		}
		req.RemoteDevice = ""
		text, ok, err = requestText(t.Context(), capturingRequestFake{started: &started}, req, capture)
		if !ok || err != nil || !strings.HasPrefix(text, "&#91;remote: Example]\nhello\n\n") {
			t.Fatalf("unattributed capture=%t text=%q err=%v", capture, text, err)
		}
	}
}
