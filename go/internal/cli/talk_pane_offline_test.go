package cli

import (
	"context"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// A3c. A pane target whose bound seat's recorded runtime ended: native
// delivery.rs send_messages reads status first for every route (:478-490),
// host/driver.rs send turns a present pane with an Ended runtime into
// NotSent(Offline) (:306-309), and talk_command.rs (:414-415, :451-455)
// settles the claimed wake unavailable and reports the request queued
// offline for the inbox, exit 0. Nothing reaches a channel or the pane.
func TestPaneTalkToAnEndedSeatQueuesOffline(t *testing.T) {
	records, recipient, sender := requestIdentitiesFixture()
	runtimeKey := core.ProcessIncarnation{PID: 30, StartIdentity: "old-codex"}
	binding := core.Binding{
		ID: "owned-binding", IdentityID: recipient.ID, PaneID: "%7", PanePID: 20, PaneIncarnation: new("pane-start"),
		Server:  core.ServerEvidence{Host: "tmux", Socket: "/private/tmp/go-talk-fixture.sock", ID: "server", PID: 10, StartTime: "start"},
		Session: core.BindingSessionState{RuntimeState: "ended", LastTransition: new("ended"), Runtime: &runtimeKey},
	}
	marker := binding.Marker(*recipient)
	observed := func(context.Context, ports.PaneRef) (core.EndpointProbe, error) {
		return core.EndpointProbe{State: core.EndpointProbeLive, Server: binding.Server,
			Panes: []core.PaneObservation{{ID: binding.PaneID, PID: binding.PanePID, Incarnation: binding.PaneIncarnation, Marker: &marker}}}, nil
	}
	var enqueued, settled bool
	var request core.RequestID
	var attempt core.AttemptID
	generation := core.WakeClaimGeneration{1}
	repo := &talkRecoveryRepo{callerBindingRepo: callerBindingRepo{row: binding, writes: new([]string)}, preferred: core.DriverCodex}
	repo.lost = func(core.Identity, core.Binding) *core.Binding { return &repo.row }
	app := application{
		store:  talkRecoveryStore{tx: listingTestTx{identities: records.records, bindings: repo}},
		caller: callerSelector{probe: observed, snapshot: observed},
		live: liveTalkHost{
			runtimeLiveness: func(context.Context, core.ProcessIncarnation) (runtime.State, error) { return runtime.Gone, nil },
			replacement: func(context.Context, uint64, core.DriverName) (core.ProcessIncarnation, error) {
				return core.ProcessIncarnation{}, nil
			},
			listing: func(context.Context, core.Binding) (core.EndpointProbe, error) {
				return observed(context.Background(), ports.PaneRef{})
			},
			driver: func(context.Context, core.Identity, core.Binding, core.EndpointProbe) (ports.Driver, error) {
				return nil, nil
			},
			deliver: func(context.Context, home.Root, delivery.PasteTarget, ports.DeliveryInput) (talkPaste, error) {
				t.Fatal("an ended seat received input")
				return talkPaste{Outcome: ports.DeliveryNotStarted}, nil
			},
		},
		requests: liveRequestFake{
			talkWaitFake: talkWaitFake{
				release: func(context.Context, core.AttemptID) error { return nil },
				RequestService: heldTalkRequests{accept: func(in core.PrepareRequest, _ bool) (core.PreparedRequest, error) {
					enqueued, request, attempt = true, in.RequestID, in.AttemptID
					return core.PreparedRequest{RequestID: request, AttemptID: in.AttemptID}, nil
				}}},
			claim: func(core.ReleasedWakeQuery) (core.ReleasedWakeClaim, error) {
				return core.ReleasedWakeClaim{Claimed: true, Generation: &generation}, nil
			},
			wake: func(core.ReleasedWakeProof) (*core.ReleasedWakePayload, error) {
				return &core.ReleasedWakePayload{Attempt: core.RequestAttempt{RequestID: request, AttemptID: attempt}, Message: "unknown must not paste"}, nil
			},
			settle: func(in core.ReleasedWakeSettlement) error {
				if in.Outcome != core.WakeUnavailable {
					t.Fatalf("settlement = %+v, want unavailable", in)
				}
				settled = true
				return nil
			},
		},
	}
	_ = sender
	enqueued, request, attempt = true, "request", "attempt"
	prepared := core.PreparedRequest{RequestID: request, AttemptID: attempt}
	target := delivery.PasteTarget{Pane: ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID},
		Binding: &binding, Identity: *recipient}
	report := app.deliverQueuedTalk(t.Context(), talkPlan{
		directPane: true, root: home.Root{Dir: t.TempDir()}, target: binding.PaneID,
		message: "unknown must not paste", timeout: time.Second,
	}, target, prepared, talkReport{RequestID: request, Target: binding.PaneID, Pane: binding.PaneID,
		Identity: &output.TargetIdentity{Name: string(recipient.Name), CanonicalName: recipient.CanonicalName}}, false, "")
	queued, ok := report.(talkReport)
	if !ok || queued.Status != "queued" || !queued.Offline || !enqueued || !settled {
		if failure, isFailure := report.(*output.Failure); isFailure {
			t.Fatalf("pane talk to an ended seat failed: %s %s", failure.Code, failure.Message)
		}
		t.Fatalf("pane talk to an ended seat = %+v, want queued offline", report)
	}
}
