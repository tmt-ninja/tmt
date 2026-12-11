package cli

import (
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// GO1-15 5b: native talk_command/preparation.rs:99-143. A switch handoff is
// sent only while the recipient's stored attachment is the one it was written
// for and the launcher's time budget lasts; otherwise nothing is enqueued.
func TestTalkHandoffRechecksAttachmentAndDeadlineLikeNative(t *testing.T) {
	_, recipient, _ := requestIdentitiesFixture()
	owner := core.ProcessIncarnation{PID: 41, StartIdentity: "ps-v1:owner"}
	session := "55555555-5555-4555-8555-555555555555"
	stored := core.Binding{ID: "11111111-1111-4111-8111-111111111111", IdentityID: recipient.ID, PaneID: "%7", PanePID: 12,
		Server: core.ServerEvidence{Host: "tmux"},
		Session: core.BindingSessionState{Runtime: &core.ProcessIncarnation{PID: 42, StartIdentity: "ps-v1:agent"},
			ProviderSessionID: &session, LaunchOwner: &owner}}
	clock := time.Unix(1_000, 0)
	deadline := clock.Add(handoffBudget)
	for _, tc := range []struct {
		name     string
		expected func(core.Binding) core.Binding
		now      time.Time
		enqueued bool
	}{
		{name: "unchanged", expected: func(b core.Binding) core.Binding { return b }, now: clock, enqueued: true},
		{name: "deadline ended", expected: func(b core.Binding) core.Binding { return b }, now: deadline},
		{name: "other binding", expected: func(b core.Binding) core.Binding {
			b.ID = "22222222-2222-4222-8222-222222222222"
			return b
		}, now: clock},
		{name: "other pane pid", expected: func(b core.Binding) core.Binding { b.PanePID++; return b }, now: clock},
		{name: "other launch owner", expected: func(b core.Binding) core.Binding {
			b.Session.LaunchOwner = &core.ProcessIncarnation{PID: 43, StartIdentity: "ps-v1:owner"}
			return b
		}, now: clock},
		{name: "other agent", expected: func(b core.Binding) core.Binding {
			b.Session.Runtime = &core.ProcessIncarnation{PID: 44, StartIdentity: "ps-v1:agent"}
			return b
		}, now: clock},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, _, _ := requestIdentitiesFixture()
			enqueued := false
			app := application{
				store: callerTestStore{tx: callerTestTx{identityTxFake: identityTxFake{records: store.records},
					bindings: callerBindingRepo{row: stored}}},
				requests: heldTalkRequests{accept: func(core.PrepareRequest, bool) (core.PreparedRequest, error) {
					enqueued = true
					var until uint64
					return core.PreparedRequest{RequestID: "req_11111111-0000-4000-8000-000000000000", DigestUntilMs: &until}, nil
				}},
			}
			expected := tc.expected(stored)
			report := app.talk(t.Context(), talkPlan{target: "worker", message: "notes", timeout: handoffBudget, urgent: true,
				digestKind: core.DigestKindFyi, expectedBinding: &expected, deadline: deadline,
				now: func() time.Time { return tc.now }})
			if enqueued != tc.enqueued {
				t.Fatalf("enqueued %t, report %+v", enqueued, report)
			}
			if tc.enqueued {
				return
			}
			failure, ok := report.(*output.Failure)
			if !ok || failure.Code != "IDENTITY_CONFLICT" || failure.Status != 5 ||
				failure.Message != "The handoff attachment changed or its time budget ended; nothing was sent." {
				t.Fatalf("refusal = %+v", report)
			}
		})
	}
}
