package storage

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func queueTestReply(t *testing.T, service *RequestService, id core.RequestID, originator, recipient core.IdentityID, windowMs uint64) (core.OriginatorHint, core.ReplyNoticeBatch) {
	t.Helper()
	ctx := t.Context()
	input := inboxRequest(id)
	input.Originator.IdentityID, input.Recipient, input.Route.Recipient = &originator, &recipient, &recipient
	input.Wait = false
	prepared, err := service.EnqueueWithNotifications(ctx, input, core.NotificationPolicy{DeadlineMs: 10000, TimeoutMs: 500})
	if err != nil {
		t.Fatal(err)
	}
	_, hint, err := service.SubmitResponseWithHint(ctx, core.SubmitResponse{RequestID: id, Receipt: prepared.Receipt, Body: "final"}, nil)
	if err != nil || hint == nil {
		t.Fatalf("reply hint: %+v %v", hint, err)
	}
	batch, err := service.QueueReplyNotice(ctx, core.ReplyNoticeQueue{Hint: *hint, BindingID: bindingID1,
		Text: "notice " + string(id), WindowMs: windowMs, QuietMs: 25})
	if err != nil {
		t.Fatal(err)
	}
	return *hint, batch
}

func readTestReplyBatch(t *testing.T, service *RequestService, id core.ReplyNoticeBatchID) *core.ReplyNoticeBatch {
	t.Helper()
	batch, err := service.ReadReplyNoticeBatch(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return batch
}

func electTestReplyWorker(t *testing.T, service *RequestService, batch core.ReplyNoticeBatch, worker core.ProcessIncarnation) {
	t.Helper()
	if changed, err := service.ClaimReplyNoticeWorker(t.Context(), batch, worker); err != nil || !changed {
		t.Fatalf("worker claim: %t %v", changed, err)
	}
}

func checkReplyNotice(t *testing.T, service *RequestService, id core.RequestID, want core.WakeState) {
	t.Helper()
	notice, err := service.ReadNotification(t.Context(), id)
	if err != nil || notice == nil || notice.Reply != want {
		t.Fatalf("reply state %s: %+v %v, want %s", id, notice, err, want)
	}
}

func TestReplyNoticeDuplicateQueueIsImmutable(t *testing.T) {
	parallelStorageFixture(t)
	store, service, clock := seedRequestService(t)
	ctx := t.Context()
	hint, original := queueTestReply(t, service, "first", "sender", "receiver", 250)
	clock.ms += 60
	before := noticeChanges(t, store)
	retry, err := service.QueueReplyNotice(ctx, core.ReplyNoticeQueue{Hint: hint, BindingID: bindingID2,
		Text: "replacement text", WindowMs: 600, QuietMs: 350})
	if err != nil || !reflect.DeepEqual(retry, original) || retry.DueMs != 10250 {
		t.Fatalf("replay changed batch: %+v, original %+v, %v", retry, original, err)
	}
	requireNoNoticeWrites(t, store, before)
	worker := core.ProcessIncarnation{PID: 321, StartIdentity: "worker"}
	electTestReplyWorker(t, service, original, worker)
	claim, err := service.ClaimReplyNoticeSend(ctx, original.ID, worker)
	want := []core.ReplyNoticeFrame{{RequestID: "first", Text: "notice first"}}
	if err != nil || claim.Kind != core.ReplyNoticeReady || !reflect.DeepEqual(claim.Frames, want) {
		t.Fatalf("duplicate queue changed frame: %+v %v", claim, err)
	}
}

func TestReplyNoticeGoneWorkerRetiresOnlyAttemptedFrames(t *testing.T) {
	parallelStorageFixture(t)
	for _, recoverByRelease := range []bool{false, true} {
		t.Run(fmt.Sprintf("release=%t", recoverByRelease), func(t *testing.T) {
			store, service, clock := seedRequestService(t)
			ctx := t.Context()
			_, first := queueTestReply(t, service, "first", "sender", "receiver", 125)
			_, second := queueTestReply(t, service, "second", "sender", "receiver", 125)
			if first.ID != second.ID {
				t.Fatal("same fixed window split")
			}
			worker := core.ProcessIncarnation{PID: 321, StartIdentity: "old-worker"}
			successor := core.ProcessIncarnation{PID: 321, StartIdentity: "new-worker"}
			electTestReplyWorker(t, service, first, worker)
			claim, err := service.ClaimReplyNoticeSend(ctx, first.ID, worker)
			if err != nil || claim.Kind != core.ReplyNoticeReady || len(claim.Frames) != 2 {
				t.Fatalf("send claim: %+v %v", claim, err)
			}
			if got, err := service.AdmitReplyNoticeFrame(ctx, first.ID, worker, "first"); err != nil || got != core.ReplyNoticeAdmitted {
				t.Fatalf("first transport: %s %v", got, err)
			}
			before := noticeChanges(t, store)
			if err := service.SettleReplyNoticeFrame(ctx, first.ID, worker, "second", core.WakeSent); err != nil {
				t.Fatal(err)
			}
			requireNoNoticeWrites(t, store, before)
			clock.ms += 1000
			gone := readTestReplyBatch(t, service, first.ID)
			if recoverByRelease {
				if changed, err := service.ReleaseReplyNoticeSend(ctx, *gone); err != nil || !changed {
					t.Fatalf("dead sender release: %t %v", changed, err)
				}
			}
			electTestReplyWorker(t, service, *gone, successor)
			if updated := readTestReplyBatch(t, service, first.ID); updated == nil || updated.DueMs != first.DueMs ||
				updated.WindowMs != first.WindowMs || updated.QuietMs != first.QuietMs || updated.Sending || !updated.Pending {
				t.Fatalf("recovery renewed the window or lost pending work: %+v", updated)
			}
			checkReplyNotice(t, service, "first", core.WakeUncertain)
			checkReplyNotice(t, service, "second", core.WakeClaimed)
			claim, err = service.ClaimReplyNoticeSend(ctx, first.ID, successor)
			if err != nil || claim.Kind != core.ReplyNoticeReady || len(claim.Frames) != 1 || claim.Frames[0].RequestID != "second" {
				t.Fatalf("recovery reopened attempted input: %+v %v", claim, err)
			}
			before = noticeChanges(t, store)
			if changed, err := service.ReleaseReplyNoticeSend(ctx, *gone); err != nil || changed {
				t.Fatalf("stale release took the successor: %t %v", changed, err)
			}
			if got, err := service.AdmitReplyNoticeFrame(ctx, first.ID, worker, "second"); err != nil || got != core.ReplyNoticeAdmissionLost {
				t.Fatalf("old worker transport: %s %v", got, err)
			}
			if err := service.SettleReplyNoticeBatch(ctx, first.ID, worker, core.WakeSent); err != nil {
				t.Fatal(err)
			}
			requireNoNoticeWrites(t, store, before)
			if got, err := service.AdmitReplyNoticeFrame(ctx, first.ID, successor, "second"); err != nil || got != core.ReplyNoticeAdmitted {
				t.Fatalf("successor transport: %s %v", got, err)
			}
			if err := service.SettleReplyNoticeBatch(ctx, first.ID, successor, core.WakeSent); err != nil {
				t.Fatal(err)
			}
			checkReplyNotice(t, service, "second", core.WakeSent)
			if finished := readTestReplyBatch(t, service, first.ID); finished != nil {
				t.Fatalf("completed batch remains: %+v", finished)
			}
		})
	}
}

func TestReplyNoticeHeldFallbackNeverAdmitsRemainingFrames(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	editResumeFixture(t, store, "INSERT INTO identities(id,name,canonical_name,lifetime,created_at,updated_at) SELECT ?, 'Lead', 'lead', lifetime, created_at, updated_at FROM identities WHERE id=?",
		holdPolicyOwner, bindingOwnerID)
	service := NewRequestService(store, &requestClock{ms: 10_000})
	_, batch := queueTestReply(t, service, "attempted", bindingOwnerID, bindingOtherID, 50)
	_, direct := queueTestReply(t, service, "direct", bindingOwnerID, holdPolicyOwner, 50)
	_, held := queueTestReply(t, service, "held", bindingOwnerID, bindingOtherID, 50)
	if direct.ID != batch.ID || held.ID != batch.ID {
		t.Fatal("same binding and originator split the batch")
	}
	worker := core.ProcessIncarnation{PID: 500, StartIdentity: "worker"}
	electTestReplyWorker(t, service, batch, worker)
	if claim, err := service.ClaimReplyNoticeSend(ctx, batch.ID, worker); err != nil || claim.Kind != core.ReplyNoticeReady {
		t.Fatalf("send claim: %+v %v", claim, err)
	}
	if admission, err := service.AdmitReplyNoticeFrame(ctx, batch.ID, worker, "attempted"); err != nil || admission != core.ReplyNoticeAdmitted {
		t.Fatalf("attempted: %s %v", admission, err)
	}
	if _, err := store.WritePolicy(ctx, core.DigestPolicyWrite{IdentityID: bindingOwnerID, OwnerID: holdPolicyOwner,
		SetterID: holdPolicyOwner, NowMs: 10000, UntilMs: 20000}); err != nil {
		t.Fatal(err)
	}
	editResumeFixture(t, store, `CREATE TRIGGER reject_reply_hold BEFORE INSERT ON focus_items
		BEGIN SELECT RAISE(ABORT,'hold rejected'); END`)
	before := noticeChanges(t, store)
	if admission, err := service.AdmitReplyNoticeFallback(ctx, batch.ID, worker); err == nil || admission != core.ReplyNoticeAdmissionLost {
		t.Fatalf("failed hold granted transport: %s %v", admission, err)
	}
	requireNoNoticeWrites(t, store, before)
	checkReplyNotice(t, service, "held", core.WakeClaimed)
	editResumeFixture(t, store, "DROP TRIGGER reject_reply_hold")
	if admission, err := service.AdmitReplyNoticeFallback(ctx, batch.ID, worker); err != nil || admission != core.ReplyNoticeHeld {
		t.Fatalf("held fallback: %s %v", admission, err)
	}
	var heldCount, pending, attempted uint64
	if err := store.db.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM focus_items WHERE identity_id=? AND request_id='held' AND kind='result' AND source='result'),
		(SELECT COUNT(*) FROM reply_notices WHERE batch_id=? AND request_id='direct' AND attempted=0),
		(SELECT COUNT(*) FROM reply_notices WHERE batch_id=? AND request_id='attempted' AND attempted=1)`,
		bindingOwnerID, batch.ID, batch.ID).Scan(&heldCount, &pending, &attempted); err != nil || heldCount != 1 || pending != 1 || attempted != 1 {
		t.Fatalf("fallback hold, pending, attempted = %d %d %d %v", heldCount, pending, attempted, err)
	}
	checkReplyNotice(t, service, "held", core.WakeUnavailable)
	checkReplyNotice(t, service, "direct", core.WakeClaimed)
	checkReplyNotice(t, service, "attempted", core.WakeClaimed)
	exchange, err := service.ShowX(ctx, bindingOwnerID, core.XOutgoing, "held")
	if err != nil || exchange.Exchange.Acknowledged {
		t.Fatalf("diversion changed attention: %+v %v", exchange, err)
	}
}

func TestReplyNoticeImmediateTimeoutChecksFinalOnlyAtClaim(t *testing.T) {
	parallelStorageFixture(t)
	store, service, clock, reply, _ := noticeFixture(t, false)
	ctx := t.Context()
	clock.ms = 11000
	hint, err := service.ClaimTimeoutHint(ctx, reply.RequestID)
	if err != nil || hint == nil {
		t.Fatalf("timeout claim: %+v %v", hint, err)
	}
	if _, err := service.SubmitResponse(ctx, reply); err != nil {
		t.Fatal(err)
	}
	before := noticeChanges(t, store)
	stale := *hint
	stale.TimeoutMs++
	if admission, err := service.DivertClaimedHint(ctx, stale); err != nil || admission != core.ReplyNoticeAdmissionLost {
		t.Fatalf("stale immediate notice: %s %v", admission, err)
	}
	if admission, err := service.DivertClaimedHint(ctx, *hint); err != nil || admission != core.ReplyNoticeAdmitted {
		t.Fatalf("late final reset the native timeout decision: %s %v", admission, err)
	}
	requireNoNoticeWrites(t, store, before)
}

func TestReplyNoticeImmediateTimeoutDivertsUnderNewDigestPolicy(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	in := holdRequest()
	in.Originator.IdentityID, in.Recipient, in.Route.Recipient = in.Recipient, in.Originator.IdentityID, in.Originator.IdentityID
	in.Wait = false
	clock := &requestClock{ms: 10_000}
	service := NewRequestService(store, clock)
	if _, err := service.EnqueueWithNotifications(ctx, in, core.NotificationPolicy{DeadlineMs: 10_000, TimeoutMs: 1000}); err != nil {
		t.Fatal(err)
	}
	hint, err := service.ClaimTimeoutHint(ctx, in.RequestID)
	if err != nil || hint == nil {
		t.Fatalf("timeout claim: %+v %v", hint, err)
	}
	editResumeFixture(t, store, "INSERT INTO identities(id,name,canonical_name,lifetime,created_at,updated_at) SELECT ?, 'Lead', 'lead', lifetime, created_at, updated_at FROM identities WHERE id=?",
		holdPolicyOwner, bindingOwnerID)
	if _, err := store.WritePolicy(ctx, core.DigestPolicyWrite{IdentityID: bindingOwnerID, OwnerID: holdPolicyOwner,
		SetterID: holdPolicyOwner, NowMs: 10000, UntilMs: 20000}); err != nil {
		t.Fatal(err)
	}
	if admission, err := service.DivertClaimedHint(ctx, *hint); err != nil || admission != core.ReplyNoticeHeld {
		t.Fatalf("timeout diversion: %s %v", admission, err)
	}
	notice, err := service.ReadNotification(ctx, in.RequestID)
	if err != nil || notice == nil || notice.Timeout != core.WakeUnavailable || notice.Reply != core.WakeNotAttempted {
		t.Fatalf("diverted timeout state: %+v %v", notice, err)
	}
	var count uint64
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM focus_items
		WHERE identity_id=? AND request_id=? AND source='timeout' AND kind='fyi'`, bindingOwnerID, in.RequestID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("timeout hold: %d %v", count, err)
	}
	before := noticeChanges(t, store)
	if admission, err := service.DivertClaimedHint(ctx, *hint); err != nil || admission != core.ReplyNoticeAdmissionLost {
		t.Fatalf("replayed diverted timeout: %s %v", admission, err)
	}
	requireNoNoticeWrites(t, store, before)
}

func TestReplyNoticePendingLimitAndOneSenderPerBinding(t *testing.T) {
	parallelStorageFixture(t)
	store, service, clock := seedRequestService(t)
	ctx := t.Context()
	var batches []core.ReplyNoticeBatch
	for i := 0; i < 5; i++ {
		_, batch := queueTestReply(t, service, core.RequestID(fmt.Sprintf("frame%d", i)), "sender", "receiver", 0)
		batches = append(batches, batch)
		clock.ms++
	}
	listed, err := service.PendingReplyNoticeBatches(ctx, bindingID1)
	if err != nil || !reflect.DeepEqual(listed, batches[:4]) {
		t.Fatalf("pending limit or order: %+v %v", listed, err)
	}
	first := core.ProcessIncarnation{PID: 500, StartIdentity: "first-worker"}
	second := core.ProcessIncarnation{PID: 501, StartIdentity: "second-worker"}
	electTestReplyWorker(t, service, batches[0], first)
	electTestReplyWorker(t, service, batches[1], second)
	if claim, err := service.ClaimReplyNoticeSend(ctx, batches[0].ID, first); err != nil || claim.Kind != core.ReplyNoticeReady {
		t.Fatalf("first sender: %+v %v", claim, err)
	}
	before := noticeChanges(t, store)
	if claim, err := service.ClaimReplyNoticeSend(ctx, batches[1].ID, second); err != nil || claim.Kind != core.ReplyNoticeWaiting ||
		claim.Blocking == nil || claim.Blocking.ID != batches[0].ID || len(claim.Frames) != 0 {
		t.Fatalf("second sender: %+v %v", claim, err)
	}
	requireNoNoticeWrites(t, store, before)
}

func TestReplyNoticeWindowHoldsAtMost128Frames(t *testing.T) {
	parallelStorageFixture(t)
	store, service, clock := seedRequestService(t)
	_, first := queueTestReply(t, service, "cap000", "sender", "receiver", 125)
	// The shared migrated fixture already supplies the schema. Seed the
	// fixed window's existing members in a single transaction and exercise
	// the 128th and 129th enqueues through the public writer.
	err := store.transact(t.Context(), false, func(r records) error {
		for i := 1; i <= 126; i++ {
			in := inboxRequest(core.RequestID(fmt.Sprintf("cap%03d", i)))
			in.Wait = false
			attempt, err := prepareAttempt(in, uint64(clock.ms))
			if err != nil {
				return err
			}
			if err := r.Requests().Insert(attempt, in.Message); err != nil {
				return err
			}
			if _, err := r.exec(`INSERT INTO request_notifications(request_id,deadline_ms,timeout_ms,reply_state)
				VALUES(?,10000,500,'claimed')`, in.RequestID); err != nil {
				return err
			}
			if _, err := r.exec(`INSERT INTO reply_notices(request_id,batch_id,text) VALUES(?,?,?)`,
				in.RequestID, first.ID, "notice "+string(in.RequestID)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	_, last := queueTestReply(t, service, "cap127", "sender", "receiver", 125)
	_, overflow := queueTestReply(t, service, "cap128", "sender", "receiver", 125)
	if last.ID != first.ID || overflow.ID == first.ID {
		t.Fatalf("frame 128 used batch %s, frame 129 used %s, first is %s", last.ID, overflow.ID, first.ID)
	}
	worker := core.ProcessIncarnation{PID: 599, StartIdentity: "worker"}
	electTestReplyWorker(t, service, first, worker)
	claim, err := service.ClaimReplyNoticeSend(t.Context(), first.ID, worker)
	if err != nil || claim.Kind != core.ReplyNoticeReady || len(claim.Frames) != 128 ||
		claim.Frames[0].RequestID != "cap000" || claim.Frames[127].RequestID != "cap127" {
		t.Fatalf("send member limit or order: %s, %d frames, %v", claim.Kind, len(claim.Frames), err)
	}
}
