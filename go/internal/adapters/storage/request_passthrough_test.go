package storage

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func passthroughFixtureInput() core.PrepareRequest {
	in := holdRequest()
	in.Message = "exact typed text 😺\n "
	in.DeliveryPolicy = &core.RequestDeliveryPolicy{Kind: core.DigestKindFyi, Mode: core.RequestDeliveryPassthrough, Automatic: true}
	return in
}

func claimPassthroughFixture(t *testing.T, service *RequestService, in core.PrepareRequest) core.ReleasedWakeProof {
	t.Helper()
	prepared, err := service.Enqueue(t.Context(), in)
	if err != nil || prepared.Receipt != "" || prepared.DigestUntilMs != nil {
		t.Fatalf("passthrough enqueue: %+v %v", prepared, err)
	}
	claim, err := service.ClaimPassthroughWake(t.Context(), in.RequestID, *in.Recipient)
	if err != nil || !claim.Claimed || claim.Generation == nil || claim.State != core.WakeClaimed {
		t.Fatalf("passthrough claim: %+v %v", claim, err)
	}
	return core.ReleasedWakeProof{RequestID: in.RequestID, RecipientID: *in.Recipient, Generation: *claim.Generation}
}

func TestPassthroughOnlyAnActivePersonMayPublishSilentInboxInput(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	service := NewRequestService(store, &requestClock{ms: 10000})
	ctx := t.Context()
	in := passthroughFixtureInput()
	before := noticeChanges(t, store)
	_, err := service.Enqueue(ctx, in)
	requireRequestFailure(t, err, "REQUEST_INPUT_INVALID", 1)
	requireNoNoticeWrites(t, store, before)

	editResumeFixture(t, store, "INSERT INTO identity_metadata VALUES (?,'user','true')", *in.Originator.IdentityID)
	pane := paneRequest(in.RequestID)
	pane.Originator, pane.Recipient, pane.DeliveryPolicy = in.Originator, in.Recipient, in.DeliveryPolicy
	before = noticeChanges(t, store)
	_, err = service.Prepare(ctx, pane)
	requireRequestFailure(t, err, "REQUEST_INPUT_INVALID", 1)
	requireNoNoticeWrites(t, store, before)

	prepared, err := service.EnqueueWithNotifications(ctx, in, core.NotificationPolicy{DeadlineMs: 11000, TimeoutMs: 1000})
	if err != nil || prepared.Receipt != "" {
		t.Fatalf("valid input: %+v %v", prepared, err)
	}
	before = noticeChanges(t, store)
	query := core.ReleasedWakeQuery{RequestID: in.RequestID, RecipientID: *in.Recipient}
	if claim, err := service.ClaimReleasedWake(ctx, query); err != nil || claim.Claimed || claim.Generation != nil {
		t.Fatalf("ordinary wake claimed typed input: %+v %v", claim, err)
	}
	requireNoNoticeWrites(t, store, before)
	var wait bool
	var attention uint64
	var deadline *uint64
	err = store.db.QueryRowContext(ctx, "SELECT wait_active,recipient_attention_revision,receipt_deadline_ms FROM request_attempts WHERE request_id=?", in.RequestID).
		Scan(&wait, &attention, &deadline)
	if err != nil || wait || attention != 0 || deadline != nil {
		t.Fatalf("typed input published request rights: wait=%t attention=%d deadline=%v %v", wait, attention, deadline, err)
	}
	notice, err := service.ReadNotification(ctx, in.RequestID)
	if err != nil || notice != nil {
		t.Fatalf("typed input published notification rights: %+v %v", notice, err)
	}
	page, err := service.Inbox(ctx, core.InboxQuery{Recipient: *in.Recipient})
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("typed input is in the recipient inbox: %+v %v", page, err)
	}
	if result, err := service.Result(ctx, in.RequestID); err != nil || result.Status != core.ResponseNotRequired {
		t.Fatalf("typed input expected a final: %+v %v", result, err)
	}
	outgoing, err := service.ShowX(ctx, *in.Originator.IdentityID, core.XOutgoing, in.RequestID)
	if err != nil || outgoing.Exchange.Mode != "passthrough" {
		t.Fatalf("typed exchange missing from sender: %+v %v", outgoing, err)
	}
}

func TestPassthroughCapturePrecedesTransportAndRetainsOnlyAdmittedEvidence(t *testing.T) {
	for _, test := range []struct {
		outcome core.WakeState
		bind    bool
		want    string
	}{
		{outcome: core.WakeSent, want: "pending"},
		{outcome: core.WakeUncertain, want: "pending"},
		{outcome: core.WakeUnavailable},
		{outcome: core.WakeUnavailable, bind: true, want: "bound"},
	} {
		t.Run(string(test.outcome)+test.want, func(t *testing.T) {
			parallelStorageFixture(t)
			store := bindingFixture(t)
			clock := &requestClock{ms: 10000}
			service := NewRequestService(store, clock)
			ctx := t.Context()
			in := passthroughFixtureInput()
			editResumeFixture(t, store, "INSERT INTO identity_metadata VALUES (?,'user','true')", *in.Originator.IdentityID)
			proof := claimPassthroughFixture(t, service, in)
			var state string
			var claimedAt uint64
			err := store.db.QueryRowContext(ctx, "SELECT state,delivered_at_ms FROM request_passthrough WHERE request_id=?", in.RequestID).
				Scan(&state, &claimedAt)
			if err != nil || state != "pending" || claimedAt != 10000 {
				t.Fatalf("pre-input capture: %s %d %v", state, claimedAt, err)
			}
			payload, err := service.ReadClaimedWake(ctx, proof)
			if err != nil || payload == nil || payload.Message != in.Message || payload.ThreadRoot != nil {
				t.Fatalf("unframed payload: %+v %v", payload, err)
			}
			if test.bind {
				editResumeFixture(t, store, `UPDATE request_passthrough SET state='bound',bound_session='verified',
					bound_at_ms=10000 WHERE request_id=?`, in.RequestID)
			}
			clock.ms++
			if err := service.SettleReleasedWake(ctx, core.ReleasedWakeSettlement{Proof: proof, Outcome: test.outcome}); err != nil {
				t.Fatal(err)
			}
			err = store.db.QueryRowContext(ctx, `SELECT COALESCE(
				(SELECT state FROM request_passthrough WHERE request_id=?),'')`, in.RequestID).Scan(&state)
			if err != nil || state != test.want {
				t.Fatalf("settled capture = %q %v, want %q", state, err, test.want)
			}
			before := noticeChanges(t, store)
			if claim, err := service.ClaimPassthroughWake(ctx, in.RequestID, *in.Recipient); err != nil || claim.Claimed || claim.State != test.outcome {
				t.Fatalf("terminal input reopened: %+v %v", claim, err)
			}
			requireNoNoticeWrites(t, store, before)
		})
	}
}

func TestPassthroughSentFoldsExactWorkingTurnAndAnswersOldestWithoutHint(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	seedAdvisoryWakeActivity(t, store, "working")
	clock := &requestClock{ms: 10000}
	service := NewRequestService(store, clock)
	ctx := t.Context()
	in := passthroughFixtureInput()
	editResumeFixture(t, store, "INSERT INTO identity_metadata VALUES (?,'user','true')", *in.Originator.IdentityID)
	originator, recipient := *in.Recipient, *in.Originator.IdentityID
	for _, id := range []core.RequestID{"reverse-oldest", "reverse-newest"} {
		reverse := inboxRequest(id)
		reverse.Originator.IdentityID, reverse.Recipient, reverse.Route.Recipient = &originator, &recipient, &recipient
		reverse.Wait = false
		if _, err := service.EnqueueWithNotifications(ctx, reverse, core.NotificationPolicy{DeadlineMs: 11000, TimeoutMs: 1000}); err != nil {
			t.Fatal(err)
		}
		clock.ms++
	}
	proof := claimPassthroughFixture(t, service, in)
	clock.ms++
	if err := service.SettleReleasedWake(ctx, core.ReleasedWakeSettlement{Proof: proof, Outcome: core.WakeSent}); err != nil {
		t.Fatal(err)
	}
	var state, session, turn string
	var folded bool
	err := store.db.QueryRowContext(ctx, "SELECT state,bound_session,bound_turn,folded FROM request_passthrough WHERE request_id=?", in.RequestID).
		Scan(&state, &session, &turn, &folded)
	if err != nil || state != "bound" || session != "captured-session" || turn != "test-turn" || !folded {
		t.Fatalf("verified Working capture: %s %s %s %t %v", state, session, turn, folded, err)
	}
	answer, err := service.Result(ctx, "reverse-oldest")
	if err != nil || answer.Final == nil || answer.Final.Body != in.Message {
		t.Fatalf("oldest answer: %+v %v", answer, err)
	}
	newest, err := service.Result(ctx, "reverse-newest")
	if err != nil || newest.Final != nil {
		t.Fatalf("second reverse request was answered: %+v %v", newest, err)
	}
	checkReplyNotice(t, service, "reverse-oldest", core.WakeNotAttempted)
}

func TestPassthroughDoesNotFoldIntoTurnThatStartedAfterPreparation(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	seedAdvisoryWakeActivity(t, store, "working")
	clock := &requestClock{ms: 10000}
	service := NewRequestService(store, clock)
	ctx := t.Context()
	in := passthroughFixtureInput()
	editResumeFixture(t, store, "INSERT INTO identity_metadata VALUES (?,'user','true')", *in.Originator.IdentityID)
	proof := claimPassthroughFixture(t, service, in)
	clock.ms = 10002
	editResumeFixture(t, store, `UPDATE identity_session_preferences
		SET driver_state=json_set(driver_state,'$.activity.sinceMs',10001,'$.activity.lastActivityMs',10001)
		WHERE identity_id=?`, *in.Recipient)
	if err := service.SettleReleasedWake(ctx, core.ReleasedWakeSettlement{Proof: proof, Outcome: core.WakeSent}); err != nil {
		t.Fatal(err)
	}
	var state string
	var folded bool
	err := store.db.QueryRowContext(ctx, "SELECT state,folded FROM request_passthrough WHERE request_id=?", in.RequestID).Scan(&state, &folded)
	if err != nil || state != "pending" || folded {
		t.Fatalf("newer turn was given earlier input: %s %t %v", state, folded, err)
	}
}
