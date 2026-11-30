package storage

import (
	"errors"
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const remoteWriteTarget core.IdentityID = "7f0c2f2e-2b1a-4c1e-9d2a-0a1b2c3d4e5f"

func remoteWriteRequest(id core.RequestID, attempt core.AttemptID, target core.IdentityID) core.PrepareRequest {
	sender := core.IdentityID("sender")
	return core.PrepareRequest{
		RequestID: id, AttemptID: attempt, Kind: core.RequestKindRequest, Origin: core.RequestOriginPerson,
		Originator: core.Originator{Kind: core.OriginatorExplicit, IdentityID: &sender},
		Message:    "hello across machines", RetentionDays: 7, ExpiresAtMs: 10_000 + 3_600_001,
		Route: core.RequestRoute{Kind: core.RequestRouteRemote, Remote: &core.RemoteRequestRoute{
			Remote: "bob", TargetID: &target, TargetName: "reviewer", SenderName: "Ben",
		}},
	}
}

func remoteAttemptStatus(t *testing.T, store *Storage, id core.RequestID) core.AttemptStatus {
	t.Helper()
	var status core.AttemptStatus
	if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
		attempt, err := tx.Requests().FindByID(id)
		if err != nil || attempt == nil {
			t.Fatalf("remote attempt %s: %+v %v", id, attempt, err)
		}
		status = attempt.Status
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return status
}

// Native storage/requests/service_tests/remote_route.rs
// a_remote_request_belongs_to_its_originator_alone_and_every_reader_copes.
func TestRemoteRequestBelongsToItsOriginatorAlone(t *testing.T) {
	parallelStorageFixture(t)
	store, service, _ := seedRequestService(t)
	ctx := t.Context()
	in := remoteWriteRequest(remoteReadID, remoteReadAttempt, remoteWriteTarget)
	prepared, err := service.Prepare(ctx, in)
	if err != nil || prepared.Receipt != core.EncodeReceipt(in.RequestID, in.AttemptID, in.Route) {
		t.Fatalf("prepare remote: %+v %v", prepared, err)
	}
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		attempt, err := tx.Requests().FindByID(remoteReadID)
		if err != nil || attempt == nil || attempt.Recipient != nil || attempt.Status != core.AttemptPrepared ||
			!reflect.DeepEqual(attempt.Route, in.Route) {
			t.Fatalf("stored remote attempt: %+v %v", attempt, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := service.BeginSend(ctx, prepared.AttemptID); err != nil {
		t.Fatal(err)
	}
	if err := service.Settle(ctx, prepared.AttemptID, core.SettlementSent); err != nil {
		t.Fatal(err)
	}
	if got := remoteAttemptStatus(t, store, remoteReadID); got != core.AttemptSent {
		t.Fatalf("remote status %q", got)
	}
	page, err := service.ListX(ctx, core.XQuery{Identity: "sender", Direction: core.XOutgoing})
	if err != nil || len(page.Items) != 1 || page.Items[0].RequestID != remoteReadID || page.Items[0].Recipient != nil {
		t.Fatalf("originator list: %+v %v", page, err)
	}
	if _, err := service.ShowX(ctx, "sender", core.XOutgoing, remoteReadID); err != nil {
		t.Fatal(err)
	}
	for _, identity := range []core.IdentityID{"sender", "receiver", "other"} {
		incoming, err := service.ListX(ctx, core.XQuery{Identity: identity, Direction: core.XIncoming})
		if err != nil || len(incoming.Items) != 0 {
			t.Fatalf("%s incoming: %+v %v", identity, incoming, err)
		}
		inbox, err := service.Inbox(ctx, core.InboxQuery{Recipient: identity})
		if err != nil || len(inbox.Items) != 0 {
			t.Fatalf("%s inbox: %+v %v", identity, inbox, err)
		}
	}
	if result, err := service.Result(ctx, remoteReadID); err != nil || result.Final != nil {
		t.Fatalf("unanswered remote result: %+v %v", result, err)
	}
}

// Native remote_route.rs a_remote_request_needs_a_confirmed_sender_a_request_kind_and_a_canonical_target.
func TestRemoteRequestNeedsConfirmedSenderRequestKindAndCanonicalTarget(t *testing.T) {
	parallelStorageFixture(t)
	store, service, _ := seedRequestService(t)
	ctx := t.Context()
	refused := func(change func(*core.PrepareRequest), target core.IdentityID) bool {
		in := remoteWriteRequest(remoteReadID, "attempt-refused", target)
		change(&in)
		_, err := service.Prepare(ctx, in)
		return err != nil
	}
	same := func(*core.PrepareRequest) {}
	if !refused(func(in *core.PrepareRequest) { in.Originator = core.Originator{Kind: core.OriginatorUnknown} }, remoteWriteTarget) {
		t.Fatal("anonymous remote request was admitted")
	}
	if !refused(func(in *core.PrepareRequest) { in.Kind = core.RequestKindAnnouncement }, remoteWriteTarget) {
		t.Fatal("remote announcement was admitted")
	}
	for _, target := range []core.IdentityID{"7F0C2F2E-2B1A-4C1E-9D2A-0A1B2C3D4E5F", "00000000-0000-0000-0000-000000000000", "reviewer"} {
		if !refused(same, target) {
			t.Fatalf("non-canonical target %q was admitted", target)
		}
	}
	if refused(func(in *core.PrepareRequest) { in.Originator.Kind = core.OriginatorVerified }, remoteWriteTarget) {
		t.Fatal("verified remote request was refused")
	}
	if got := remoteAttemptStatus(t, store, remoteReadID); got != core.AttemptPrepared {
		t.Fatalf("admitted remote status %q", got)
	}
}

// Native remote_route.rs only_a_remote_request_can_be_held_for_later_delivery.
func TestOnlyARemoteRequestCanBeHeldForLaterDelivery(t *testing.T) {
	parallelStorageFixture(t)
	store, service, _ := seedRequestService(t)
	ctx := t.Context()
	remote, err := service.Prepare(ctx, remoteWriteRequest(remoteReadID, remoteReadAttempt, remoteWriteTarget))
	if err != nil {
		t.Fatal(err)
	}
	if err := service.BeginSend(ctx, remote.AttemptID); err != nil {
		t.Fatal(err)
	}
	if err := service.Settle(ctx, remote.AttemptID, core.SettlementHeld); err != nil {
		t.Fatal(err)
	}
	if got := remoteAttemptStatus(t, store, remoteReadID); got != core.AttemptQueued {
		t.Fatalf("held remote status %q", got)
	}
	// Settling again with the same outcome is a no-op; a different one is refused.
	if err := service.Settle(ctx, remote.AttemptID, core.SettlementHeld); err != nil {
		t.Fatal(err)
	}
	if err := service.Settle(ctx, remote.AttemptID, core.SettlementSent); !errors.Is(err, core.ErrAttemptState) {
		t.Fatalf("held remote resettled as sent: %v", err)
	}

	// A local route has no later delivery to wait for.
	inbox, err := service.Prepare(ctx, inboxRequest("req_66666666-6666-4666-8666-666666666666"))
	if err != nil {
		t.Fatal(err)
	}
	if err := service.BeginSend(ctx, inbox.AttemptID); err != nil {
		t.Fatal(err)
	}
	if err := service.Settle(ctx, inbox.AttemptID, core.SettlementHeld); !errors.Is(err, core.ErrAttemptState) {
		t.Fatalf("inbox request held: %v", err)
	}
}

// Native remote_route.rs a_remote_request_takes_one_final_with_its_receipt_and_every_reader_lists_it.
func TestRemoteRequestTakesOneFinalWithItsReceipt(t *testing.T) {
	parallelStorageFixture(t)
	store, service, _ := seedRequestService(t)
	ctx := t.Context()
	in := remoteWriteRequest(remoteReadID, remoteReadAttempt, remoteWriteTarget)
	prepared, err := service.Prepare(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.BeginSend(ctx, prepared.AttemptID); err != nil {
		t.Fatal(err)
	}
	if err := service.Settle(ctx, prepared.AttemptID, core.SettlementSent); err != nil {
		t.Fatal(err)
	}
	submit := func(receipt core.Receipt, body string) (core.FinalResponse, error) {
		return service.SubmitResponse(ctx, core.SubmitResponse{RequestID: remoteReadID, Receipt: receipt, Body: body})
	}
	responses := func() (count int) {
		t.Helper()
		if err := store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM request_responses").Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	// Another request's receipt is not this one's.
	foreign := core.EncodeReceipt(remoteReadID, "another-attempt", in.Route)
	_, err = submit(foreign, "no")
	requireRequestFailure(t, err, "RESPONSE_RECEIPT_MISMATCH", 1)
	if responses() != 0 {
		t.Fatal("a mismatched receipt stored a final")
	}
	first, err := submit(prepared.Receipt, "peer answer")
	if err != nil || !reflect.DeepEqual(first.Route, in.Route) || first.Body != "peer answer" || responses() != 1 {
		t.Fatalf("first final %+v: %v", first, err)
	}
	// The stored final keeps the route, so a retry still proves its receipt.
	result, err := service.Result(ctx, remoteReadID)
	if err != nil || result.Status != core.ResponseAvailable || result.Final == nil ||
		result.Final.Body != "peer answer" || !reflect.DeepEqual(result.Final.Route, in.Route) {
		t.Fatalf("stored final %+v: %v", result, err)
	}
	if again, err := submit(prepared.Receipt, "peer answer"); err != nil || !reflect.DeepEqual(again, first) {
		t.Fatalf("identical retry %+v: %v", again, err)
	}
	_, err = submit(prepared.Receipt, "another answer")
	requireRequestFailure(t, err, "RESPONSE_CONFLICT", 5)
	_, err = submit(foreign, "peer answer")
	requireRequestFailure(t, err, "RESPONSE_RECEIPT_MISMATCH", 1)
	// The originator's exchange carries it; nobody local is its recipient.
	x, err := service.ShowX(ctx, "sender", core.XOutgoing, remoteReadID)
	if err != nil || x.Exchange.Recipient != nil || x.Exchange.Final.Response == nil || *x.Exchange.Final.Response != "peer answer" {
		t.Fatalf("originator exchange %+v: %v", x, err)
	}
}

// Native remote_route.rs an_expired_remote_final_whose_attempt_is_gone_reads_as_absent.
func TestExpiredRemoteFinalWhoseAttemptIsGoneReadsAsAbsent(t *testing.T) {
	parallelStorageFixture(t)
	store, service, _ := seedRequestService(t)
	ctx := t.Context()
	prepared, err := service.Prepare(ctx, remoteWriteRequest(remoteReadID, remoteReadAttempt, remoteWriteTarget))
	if err != nil {
		t.Fatal(err)
	}
	if err := service.BeginSend(ctx, prepared.AttemptID); err != nil {
		t.Fatal(err)
	}
	if err := service.Settle(ctx, prepared.AttemptID, core.SettlementSent); err != nil {
		t.Fatal(err)
	}
	if _, err := service.SubmitResponse(ctx, core.SubmitResponse{RequestID: remoteReadID, Receipt: prepared.Receipt, Body: "peer answer"}); err != nil {
		t.Fatal(err)
	}
	editResumeFixture(t, store, "DELETE FROM request_attempts WHERE request_id=?", remoteReadID)
	if result, err := service.Result(ctx, remoteReadID); err != nil || result.Status != core.ResponseUnavailable || result.Final != nil {
		t.Fatalf("orphan remote final %+v: %v", result, err)
	}
}

// Native withdrawal.rs withdraw_request has no Remote case: the originator
// withdraws a remote request like any other, and a later peer final is refused.
func TestRemoteRequestWithdrawsLikeAnyRequest(t *testing.T) {
	parallelStorageFixture(t)
	_, service, _ := seedRequestService(t)
	ctx := t.Context()
	prepared, err := service.Prepare(ctx, remoteWriteRequest(remoteReadID, remoteReadAttempt, remoteWriteTarget))
	if err != nil {
		t.Fatal(err)
	}
	if err := service.BeginSend(ctx, prepared.AttemptID); err != nil {
		t.Fatal(err)
	}
	if err := service.Settle(ctx, prepared.AttemptID, core.SettlementSent); err != nil {
		t.Fatal(err)
	}
	_, err = service.Withdraw(ctx, "other", remoteReadID, "not mine")
	requireRequestFailure(t, err, "REQUEST_ORIGINATOR_MISMATCH", 5)
	withdrawn, err := service.Withdraw(ctx, "sender", remoteReadID, "changed my mind")
	if err != nil || !withdrawn.Changed || withdrawn.Withdrawal.Reason != "changed my mind" {
		t.Fatalf("withdraw %+v: %v", withdrawn, err)
	}
	_, err = service.SubmitResponse(ctx, core.SubmitResponse{RequestID: remoteReadID, Receipt: prepared.Receipt, Body: "late"})
	requireRequestFailure(t, err, "REQUEST_WITHDRAWN", 5)
}
