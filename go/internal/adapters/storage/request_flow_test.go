package storage

import (
	"errors"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func requireFlowTotals(t *testing.T, store *Storage, kind core.ExchangeFlowKind, sender, recipient string, bucket, count, size uint64) {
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
	clock.ms = core.ExchangeFlowBucketMs - 1
	in := inboxRequest("req_1f2f8c9c-ecc4-46e5-9230-e08a7bf54f61")
	in.Message = "é\x00秘"
	in.ExpiresAtMs = uint64(clock.ms) + core.ExchangeFlowBucketMs
	prepared, err := service.Enqueue(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	requireFlowTotals(t, store, core.ExchangeFlowTalk, "sender", "receiver", 0, 1, 6)

	clock.ms++
	reply := core.SubmitResponse{RequestID: in.RequestID, Receipt: prepared.Receipt, Body: "answer é"}
	for range 2 {
		if _, err := service.SubmitResponse(ctx, reply); err != nil {
			t.Fatal(err)
		}
	}
	requireFlowTotals(t, store, core.ExchangeFlowReply, "receiver", "sender", core.ExchangeFlowBucketMs, 1, 9)
	before := roomFixtureCursor(t, store)
	if result, err := service.Result(ctx, in.RequestID); err != nil || result.Status != core.ResponseAvailable {
		t.Fatalf("observer = %+v, %v", result, err)
	}
	if _, got, err := service.ResultByPrefix(ctx, "87654321"); err != nil || got.Status != core.ResponseUnavailable {
		t.Fatalf("missing result = %+v, %v", got, err)
	}
	requireFlowTotals(t, store, core.ExchangeFlowResult, "receiver", "sender", core.ExchangeFlowBucketMs, 0, 0)
	if roomFixtureCursor(t, store) != before {
		t.Fatal("observation or unavailable retrieval advanced the cursor")
	}
	for _, key := range []string{"1f2f8c9c", string(in.RequestID)} {
		id, got, err := service.ResultByPrefix(ctx, key)
		if err != nil || id != in.RequestID || got.Status != core.ResponseAvailable || got.Final.Body != reply.Body {
			t.Fatalf("explicit result %q = %q %+v, %v", key, id, got, err)
		}
	}
	requireFlowTotals(t, store, core.ExchangeFlowResult, "receiver", "sender", core.ExchangeFlowBucketMs, 2, 0)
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
		requireFlowTotals(t, store, core.ExchangeFlowAck, string(scope.identity), string(scope.other), 0, 1, 0)
		for range 2 {
			if _, err := service.AckAllX(ctx, scope.identity, scope.direction); err != nil {
				t.Fatal(err)
			}
		}
		requireFlowTotals(t, store, core.ExchangeFlowAck, string(scope.identity), string(scope.other), 0, 2, 0)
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
	requireFlowTotals(t, store, core.ExchangeFlowReply, "receiver", "sender", 0, core.MaxJSSafeInteger, 0)
}

func TestReadExchangeFlowKeepsNativeOrderingWindowAndUnknownIDs(t *testing.T) {
	parallelStorageFixture(t)
	store, service, clock := seedRequestService(t)
	ctx := t.Context()
	const bucket = core.ExchangeFlowBucketMs
	const retired = "62e78db3-eaae-483a-91ab-dab91c6767a3"
	clock.ms = 3*bucket + 100
	editResumeFixture(t, store, `INSERT INTO exchange_flow VALUES
		('',?1,'talk',?2,2,7),
		(?1,'','reply',?3,3,9),
		('',?1,'talk',?3,4,8),
		('',?1,'ack',?3,5,0),
		(?1,'','result',?4,6,0),
		(?1,'','result',?5,7,0)`, retired, bucket, 2*bucket, 3*bucket, 4*bucket)
	before := roomFixtureCursor(t, store)
	got, err := service.ReadExchangeFlow(ctx, bucket+100)
	if err != nil || got.ObservedAtMs != uint64(clock.ms) || got.SinceMs != 2*bucket || len(got.Rows) != 4 {
		t.Fatalf("flow window = %+v, %v", got, err)
	}
	first, second, third, fourth := got.Rows[0], got.Rows[1], got.Rows[2], got.Rows[3]
	if first.SenderIdentityID != nil || first.RecipientIdentityID == nil || *first.RecipientIdentityID != retired ||
		first.Kind != core.ExchangeFlowAck || first.Count != 5 || first.Bytes != 0 ||
		second.Kind != core.ExchangeFlowTalk || second.Count != 4 || second.Bytes != 8 ||
		third.Kind != core.ExchangeFlowReply || third.SenderIdentityID == nil || *third.SenderIdentityID != retired ||
		third.RecipientIdentityID != nil || fourth.Kind != core.ExchangeFlowResult || fourth.BucketStartMs != 3*bucket {
		t.Fatalf("sorted historical rows = %+v", got.Rows)
	}
	earlier, err := service.ReadExchangeFlow(ctx, bucket+101)
	if err != nil || earlier.SinceMs != bucket || len(earlier.Rows) != 5 || earlier.Rows[0].BucketStartMs != bucket ||
		roomFixtureCursor(t, store) != before {
		t.Fatalf("saturating window or observation cursor = %+v, %v", earlier, err)
	}
	emptyRange, err := service.ReadExchangeFlow(ctx, 1)
	if err != nil || emptyRange.SinceMs != 3*bucket || len(emptyRange.Rows) != 1 {
		t.Fatalf("sub-bucket range = %+v, %v", emptyRange, err)
	}
	for _, invalid := range []uint64{0, core.ExchangeFlowMaxWindowMs + 1} {
		if _, err := service.ReadExchangeFlow(ctx, invalid); !errors.Is(err, core.ErrExchangeFlowRange) {
			t.Fatalf("invalid window %d = %v", invalid, err)
		}
	}
}
