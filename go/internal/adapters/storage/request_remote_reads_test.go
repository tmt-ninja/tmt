package storage

import (
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const remoteReadID core.RequestID = "req_55555555-5555-4555-8555-555555555555"
const remoteReadAttempt core.AttemptID = "attempt-remote"
const remoteReadBody = "peer's exact final 😺\n "

func seedRemoteRead(t *testing.T, store *Storage) core.RequestRoute {
	t.Helper()
	target := core.IdentityID("7f0c2f2e-2b1a-4c1e-9d2a-0a1b2c3d4e5f")
	route := core.RequestRoute{Kind: core.RequestRouteRemote, Remote: &core.RemoteRequestRoute{
		Remote: "bob", TargetID: &target, TargetName: "reviewer", SenderName: "Ben",
	}}
	editResumeFixture(t, store, `INSERT INTO request_attempts (attempt_id,request_id,route_kind,wait_active,status,
		inject_preamble,cadence_reserved,prepared_at_ms,expires_at_ms,retention_days,retention_expires_at_ms,
		originator_kind,originator_identity_id,attention_revision,remote_ref,remote_target_id,remote_target_name,
		remote_sender_name,response_submitted_at_ms)
		VALUES (?,?,'remote',0,'sent',0,0,9000,79000,7,20000,'verified','sender',1,?,?,?,?,9500)`,
		remoteReadAttempt, remoteReadID, route.Remote.Remote, route.Remote.TargetID, route.Remote.TargetName, route.Remote.SenderName)
	editResumeFixture(t, store, "INSERT INTO request_attention_identities(identity_id,latest_revision,acknowledged_through) VALUES ('sender',1,0)")
	seedRetainedRemoteFinal(t, store, remoteReadID, remoteReadAttempt)
	return route
}

func seedRetainedRemoteFinal(t *testing.T, store *Storage, id core.RequestID, attempt core.AttemptID) {
	t.Helper()
	editResumeFixture(t, store, `INSERT INTO request_responses
		(request_id,attempt_id,route_kind,body,body_bytes,submitted_at_ms,response_expires_at_ms)
		VALUES (?,?,'remote',?,?,9500,18000)`, id, attempt, remoteReadBody, len(remoteReadBody))
}

func TestRetainedRemoteRequestAndFinalUseTheRecordedOriginatorAndRoute(t *testing.T) {
	parallelStorageFixture(t)
	store, service, _ := seedRequestService(t)
	ctx := t.Context()
	route := seedRemoteRead(t, store)
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		attempt, err := tx.Requests().FindByID(remoteReadID)
		if err != nil || attempt == nil || attempt.Recipient != nil || !reflect.DeepEqual(attempt.Route, route) {
			t.Fatalf("remote attempt: %+v %v", attempt, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	assertFinal := func(got core.ResponseLookup, err error) {
		t.Helper()
		if err != nil || got.Status != core.ResponseAvailable || got.Final == nil ||
			got.Final.Body != remoteReadBody || !reflect.DeepEqual(got.Final.Route, route) {
			t.Fatalf("remote final: %+v %v", got, err)
		}
	}
	assertFinal(service.Result(ctx, remoteReadID))
	selected, result, err := service.ResultByPrefix(ctx, "55555555")
	if selected != remoteReadID {
		t.Fatalf("prefix selected %q", selected)
	}
	assertFinal(result, err)
	x, err := service.ShowX(ctx, "sender", core.XOutgoing, remoteReadID)
	if err != nil || x.Exchange.Recipient != nil || x.Receipt != nil || x.Exchange.Final.Response == nil ||
		*x.Exchange.Final.Response != remoteReadBody {
		t.Fatalf("originator exchange: %+v %v", x, err)
	}
	page, err := service.ListX(ctx, core.XQuery{Identity: "sender", Direction: core.XOutgoing})
	if err != nil || len(page.Items) != 1 || page.Items[0].RequestID != remoteReadID || page.Items[0].Recipient != nil {
		t.Fatalf("originator list: %+v %v", page, err)
	}
	_, err = service.ShowX(ctx, "other", core.XOutgoing, remoteReadID)
	requireRequestFailure(t, err, "X_NOT_FOUND", 3)
	incoming, err := service.ListX(ctx, core.XQuery{Identity: "receiver", Direction: core.XIncoming})
	if err != nil || len(incoming.Items) != 0 {
		t.Fatalf("remote request appeared locally: %+v %v", incoming, err)
	}
	inbox, err := service.Inbox(ctx, core.InboxQuery{Recipient: "receiver"})
	if err != nil || len(inbox.Items) != 0 {
		t.Fatalf("remote request appeared in local inbox: %+v %v", inbox, err)
	}

	before := noticeChanges(t, store)
	// Native correlation.rs remote digest for this stored attempt.
	const receipt core.Receipt = "v2_YJDi8bLkp-9oq18U-QUXCQ"
	final, err := service.SubmitResponse(ctx, core.SubmitResponse{RequestID: remoteReadID, Receipt: receipt, Body: remoteReadBody})
	if err != nil || final.Body != remoteReadBody || !reflect.DeepEqual(final.Route, route) {
		t.Fatalf("exact remote final replay: %+v %v", final, err)
	}
	requireNoNoticeWrites(t, store, before)

	// This fixture now represents an existing peer attempt without a final.
	// Exposing the retained route must not activate the local writer paths.
	editResumeFixture(t, store, "DELETE FROM request_responses WHERE request_id=?", remoteReadID)
	editResumeFixture(t, store, "UPDATE request_attempts SET status='prepared',response_submitted_at_ms=NULL WHERE request_id=?", remoteReadID)
	before = noticeChanges(t, store)
	requireRequestFailure(t, service.BeginSend(ctx, remoteReadAttempt), "REQUEST_STATE_ERROR", 1)
	_, err = service.Withdraw(ctx, "sender", remoteReadID, "still read-only")
	requireRequestFailure(t, err, "REQUEST_STATE_ERROR", 1)
	_, err = service.SubmitResponse(ctx, core.SubmitResponse{RequestID: remoteReadID, Receipt: receipt, Body: remoteReadBody})
	requireRequestFailure(t, err, "REQUEST_STATE_ERROR", 1)
	requireNoNoticeWrites(t, store, before)
}

func TestOrphanRemoteFinalIsAbsentAndDoesNotShadowAPrefix(t *testing.T) {
	parallelStorageFixture(t)
	store, service, _ := seedRequestService(t)
	ctx := t.Context()
	seedRetainedRemoteFinal(t, store, remoteReadID, "missing-remote-attempt")
	// An old exact-looking ID with no attempt must not suppress selection
	// of a real retained request that matches the same prefix.
	seedRetainedRemoteFinal(t, store, "55555555", "another-missing-attempt")
	before := noticeChanges(t, store)
	for _, id := range []core.RequestID{remoteReadID, "55555555"} {
		result, err := service.Result(ctx, id)
		if err != nil || result.Status != core.ResponseUnavailable || result.Final != nil {
			t.Fatalf("orphan exact %s: %+v %v", id, result, err)
		}
	}
	selected, result, err := service.ResultByPrefix(ctx, "55555555")
	if err != nil || selected != "55555555" || result.Status != core.ResponseUnavailable || result.Final != nil {
		t.Fatalf("orphan prefix: %s %+v %v", selected, result, err)
	}
	requireNoNoticeWrites(t, store, before)
	// The fixture has no acquisition path for peer requests. Seed the
	// matching native attempt separately, leaving the orphan rows intact.
	existing := core.RequestID("req_55555555-5555-4555-8555-555555555556")
	in := inboxRequest(existing)
	prepared, err := service.Enqueue(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.SubmitResponse(ctx, core.SubmitResponse{RequestID: existing, Receipt: prepared.Receipt, Body: "local"}); err != nil {
		t.Fatal(err)
	}
	selected, result, err = service.ResultByPrefix(ctx, "55555555")
	if err != nil || selected != existing || result.Final == nil || result.Final.Body != "local" {
		t.Fatalf("orphan shadowed prefix: %s %+v %v", selected, result, err)
	}
}
