package storage

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func requireFlowTotals(t *testing.T, store *Storage, kind, sender, recipient string, bucket, count, size uint64) {
	t.Helper()
	var gotCount, gotSize uint64
	err := store.db.QueryRowContext(t.Context(), `SELECT COALESCE(SUM(count),0),COALESCE(SUM(bytes),0)
		FROM exchange_flow WHERE kind=? AND sender_identity_id=? AND recipient_identity_id=? AND bucket_start_ms=?`,
		kind, sender, recipient, bucket).Scan(&gotCount, &gotSize)
	if err != nil || gotCount != count || gotSize != size {
		t.Fatalf("flow %s %s→%s at %d = (%d, %d), %v, want (%d, %d)", kind, sender, recipient, bucket, gotCount, gotSize, err, count, size)
	}
}

func TestRequestFlowCountsExactUTF8FirstReplyAndExplicitResults(t *testing.T) {
	parallelStorageFixture(t)
	store, service, clock := seedRequestService(t)
	ctx := t.Context()
	clock.ms = exchangeFlowBucketMs - 1
	in := inboxRequest("req_1f2f8c9c-ecc4-46e5-9230-e08a7bf54f61")
	in.Message = "é\x00秘"
	in.ExpiresAtMs = uint64(clock.ms) + exchangeFlowBucketMs
	prepared, err := service.Enqueue(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	requireFlowTotals(t, store, flowTalk, "sender", "receiver", 0, 1, 6)

	clock.ms++
	reply := core.SubmitResponse{RequestID: in.RequestID, Receipt: prepared.Receipt, Body: "answer é"}
	for range 2 {
		if _, err := service.SubmitResponse(ctx, reply); err != nil {
			t.Fatal(err)
		}
	}
	requireFlowTotals(t, store, flowReply, "receiver", "sender", exchangeFlowBucketMs, 1, 9)
	before := roomFixtureCursor(t, store)
	if result, err := service.Result(ctx, in.RequestID); err != nil || result.Status != core.ResponseAvailable {
		t.Fatalf("observer = %+v, %v", result, err)
	}
	if _, got, err := service.ResultByPrefix(ctx, "87654321"); err != nil || got.Status != core.ResponseUnavailable {
		t.Fatalf("missing result = %+v, %v", got, err)
	}
	requireFlowTotals(t, store, flowResult, "receiver", "sender", exchangeFlowBucketMs, 0, 0)
	if roomFixtureCursor(t, store) != before {
		t.Fatal("observation or unavailable retrieval advanced the cursor")
	}
	for _, key := range []string{"1f2f8c9c", string(in.RequestID)} {
		id, got, err := service.ResultByPrefix(ctx, key)
		if err != nil || id != in.RequestID || got.Status != core.ResponseAvailable || got.Final.Body != reply.Body {
			t.Fatalf("explicit result %q = %q %+v, %v", key, id, got, err)
		}
	}
	requireFlowTotals(t, store, flowResult, "receiver", "sender", exchangeFlowBucketMs, 2, 0)
}

func TestRequestFlowAcknowledgesOnlyNewRetainedRevisions(t *testing.T) {
	parallelStorageFixture(t)
	store, service, clock := seedRequestService(t)
	ctx := t.Context()
	first := inboxRequest("flow-one")
	second := inboxRequest("flow-two")
	expired := inboxRequest("flow-expired")
	for _, in := range []core.PrepareRequest{first, second, expired} {
		if _, err := service.Enqueue(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	editResumeFixture(t, store, "UPDATE request_attempts SET retention_expires_at_ms=? WHERE request_id=?", clock.ms, expired.RequestID)
	for _, scope := range []struct {
		identity, other core.IdentityID
		direction       core.XDirection
	}{
		{"sender", "receiver", core.XOutgoing},
		{"receiver", "sender", core.XIncoming},
	} {
		item, err := service.ShowX(ctx, scope.identity, scope.direction, first.RequestID)
		if err != nil {
			t.Fatal(err)
		}
		revision := item.Exchange.Revision
		for i := range 2 {
			ack, err := service.AckX(ctx, scope.identity, scope.direction, first.RequestID, revision)
			if err != nil || ack.Changed != (i == 0) {
				t.Fatalf("ack retry in %v = %+v, %v", scope.direction, ack, err)
			}
		}
		requireFlowTotals(t, store, flowAck, string(scope.identity), string(scope.other), 0, 1, 0)
		for range 2 {
			if _, err := service.AckAllX(ctx, scope.identity, scope.direction); err != nil {
				t.Fatal(err)
			}
		}
		requireFlowTotals(t, store, flowAck, string(scope.identity), string(scope.other), 0, 2, 0)
	}
}

func TestRequestFlowFailureRollsBackPreparationAndFinal(t *testing.T) {
	parallelStorageFixture(t)
	store, service, _ := seedRequestService(t)
	ctx := t.Context()
	in := inboxRequest("flow-rollback")
	editResumeFixture(t, store, `CREATE TRIGGER reject_flow BEFORE INSERT ON exchange_flow
		BEGIN SELECT RAISE(ABORT,'fixture flow failure'); END`)
	before := roomFixtureCursor(t, store)
	if _, err := service.Enqueue(ctx, in); err == nil {
		t.Fatal("failed talk accounting allowed a partial enqueue")
	}
	var rows int
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM request_attempts").Scan(&rows); err != nil ||
		rows != 0 || roomFixtureCursor(t, store) != before {
		t.Fatalf("flow failure leaked an attempt or advanced the cursor: %d, %v", rows, err)
	}
	editResumeFixture(t, store, "DROP TRIGGER reject_flow")
	prepared, err := service.Enqueue(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	editResumeFixture(t, store, "INSERT INTO exchange_flow VALUES ('receiver','sender','reply',0,9007199254740991,0)")
	before = roomFixtureCursor(t, store)
	if _, err := service.SubmitResponse(ctx, core.SubmitResponse{RequestID: in.RequestID, Receipt: prepared.Receipt, Body: "rejected"}); err == nil {
		t.Fatal("counter exhaustion allowed a partial final")
	}
	if got, err := service.Result(ctx, in.RequestID); err != nil || got.Status != core.ResponseUnavailable || roomFixtureCursor(t, store) != before {
		t.Fatalf("failed first final left response or attention evidence: %+v, %v", got, err)
	}
	requireFlowTotals(t, store, flowReply, "receiver", "sender", 0, core.MaxJSSafeInteger, 0)
}
