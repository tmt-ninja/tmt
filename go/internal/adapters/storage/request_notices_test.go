package storage

import (
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const noticeTestID core.RequestID = "req_abcdef01-0000-4000-8000-000000000001"

func noticeFixture(t *testing.T, wait bool) (*Storage, *RequestService, *requestClock, core.SubmitResponse, core.NotificationPolicy) {
	t.Helper()
	store, service, clock := seedRequestService(t)
	in := inboxRequest(noticeTestID)
	in.Wait = wait
	policy := core.NotificationPolicy{DeadlineMs: 11_000, TimeoutMs: 1000}
	if wait {
		policy.Waiter = &core.ProcessIncarnation{PID: 42, StartIdentity: "fixture-start"}
	}
	prepared, err := service.EnqueueWithNotifications(t.Context(), in, policy)
	if err != nil {
		t.Fatal(err)
	}
	return store, service, clock, core.SubmitResponse{RequestID: in.RequestID, Receipt: prepared.Receipt, Body: "durable final\r\n "}, policy
}

func noticeChanges(t *testing.T, store *Storage) uint64 {
	t.Helper()
	var changes uint64
	if err := store.db.QueryRowContext(t.Context(), "SELECT total_changes()").Scan(&changes); err != nil {
		t.Fatal(err)
	}
	return changes
}

func requireNoNoticeWrites(t *testing.T, store *Storage, before uint64) {
	t.Helper()
	if after := noticeChanges(t, store); after != before {
		t.Fatalf("write count changed from %d to %d", before, after)
	}
}

func TestNoticeReplyReplayDoesNotWrite(t *testing.T) {
	parallelStorageFixture(t)
	store, service, _, reply, _ := noticeFixture(t, false)
	first, hint, err := service.SubmitResponseWithHint(t.Context(), reply, nil)
	if err != nil || hint == nil || hint.Kind != core.HintReply || first.Body != reply.Body {
		t.Fatalf("first: %+v %+v %v", first, hint, err)
	}
	before := noticeChanges(t, store)
	replayed, hint, err := service.SubmitResponseWithHint(t.Context(), reply, nil)
	if err != nil || hint != nil || replayed.Body != first.Body || replayed.SubmittedAtMs != first.SubmittedAtMs {
		t.Fatalf("replay: %+v %+v %v", replayed, hint, err)
	}
	requireNoNoticeWrites(t, store, before)
	context, err := service.ReadNoticeContext(t.Context(), reply.RequestID, true)
	if err != nil || context == nil || context.Reply == nil || *context.Reply != reply.Body ||
		context.Prompt == nil || *context.Prompt != inboxRequest(reply.RequestID).Message || context.ResultID != "abcdef01" {
		t.Fatalf("notice context: %+v %v", context, err)
	}
	requireNoNoticeWrites(t, store, before)
}

// replyKeys are the acknowledgment keys of member's reply to request.
func replyKeys(t *testing.T, store *Storage, member core.IdentityID, request core.RequestID, now uint64) []ResponseTimelineAck {
	t.Helper()
	page, err := store.ReadResponseTimeline(t.Context(), ResponseTimelineQuery{IdentityID: member, Limit: 50, NowMs: now})
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range page.Entries {
		if entry.Kind == "reply" && *entry.RequestID == request {
			return entry.Acknowledgements
		}
	}
	t.Fatalf("no reply entry: %+v", page.Entries)
	return nil
}

// A key lets a reader acknowledge the reply; by itself it delivers nothing and
// acknowledges nothing.
func TestReplyKeepsItsAcknowledgmentKeyBesideTheDelivery(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	store := holdStorageFixture(t)
	service := NewRequestService(store, &requestClock{ms: 10_000})
	in := holdRequest()
	member, asker := in.Originator.IdentityID, in.Recipient
	in.Originator.IdentityID, in.Recipient, in.Route.Recipient, in.Wait = asker, member, member, false
	prepared, err := service.EnqueueWithNotifications(ctx, in, core.NotificationPolicy{DeadlineMs: 20_000, TimeoutMs: 1000})
	if err != nil {
		t.Fatal(err)
	}
	reply := core.SubmitResponse{RequestID: in.RequestID, Receipt: prepared.Receipt, Body: "result"}
	for range 2 { // The same reply again adds no key.
		if _, hint, err := service.SubmitResponseWithHint(ctx, reply, nil); err != nil || hint != nil {
			t.Fatalf("held reply: %+v %v", hint, err)
		}
	}
	item, err := service.ShowX(ctx, *asker, core.XOutgoing, in.RequestID)
	if err != nil || item.Exchange.Acknowledged {
		t.Fatalf("the reply is unread: %+v %v", item, err)
	}
	want := []ResponseTimelineAck{{IdentityID: *asker, RequestID: in.RequestID, Revision: item.Exchange.Revision}}
	if keys := replyKeys(t, store, *member, in.RequestID, 10_000); !slices.Equal(keys, want) {
		t.Fatalf("keys %+v, want %+v", keys, want)
	}
	var held string
	if err := store.db.QueryRowContext(ctx, "SELECT group_concat(source||':'||kind) FROM focus_items WHERE request_id=?", in.RequestID).
		Scan(&held); err != nil || held != "result:result" {
		t.Fatalf("Digest holds %q %v", held, err)
	}
	if _, got, err := service.ResultByPrefix(ctx, string(in.RequestID)); err != nil || got.Status != core.ResponseAvailable || got.Final.Body != reply.Body {
		t.Fatalf("result %+v %v", got, err)
	}
	if ack, err := service.AckX(ctx, *asker, core.XOutgoing, in.RequestID, want[0].Revision); err != nil || !ack.Changed {
		t.Fatalf("acknowledgment by the key: %+v %v", ack, err)
	}
	if keys := replyKeys(t, store, *member, in.RequestID, 10_000); !slices.Equal(keys, want) {
		t.Fatalf("keys after the acknowledgment %+v", keys)
	}
}

func TestNoticeBadReceiptCannotReleaseWaiter(t *testing.T) {
	parallelStorageFixture(t)
	store, service, _, reply, policy := noticeFixture(t, true)
	proof := &core.GoneWaiter{RequestID: reply.RequestID, Policy: policy}
	bad := reply
	in := inboxRequest(reply.RequestID)
	bad.Receipt = core.EncodeReceipt(in.RequestID, "wrong-attempt", in.Route)
	before := noticeChanges(t, store)
	_, hint, err := service.SubmitResponseWithHint(t.Context(), bad, proof)
	requireRequestFailure(t, err, "RESPONSE_RECEIPT_MISMATCH", 1)
	if hint != nil {
		t.Fatalf("bad receipt granted %#v", hint)
	}
	requireNoNoticeWrites(t, store, before)
	final, hint, err := service.SubmitResponseWithHint(t.Context(), reply, proof)
	if err != nil || hint == nil || final.Body != reply.Body {
		t.Fatalf("good receipt: %+v %+v %v", final, hint, err)
	}
}

func TestNoticeLosingTimeoutClaimDoesNotWrite(t *testing.T) {
	parallelStorageFixture(t)
	store, service, clock, reply, _ := noticeFixture(t, false)
	clock.ms = 11_000
	hint, err := service.ClaimTimeoutHint(t.Context(), reply.RequestID)
	if err != nil || hint == nil || hint.Kind != core.HintTimeout {
		t.Fatalf("timeout: %+v %v", hint, err)
	}
	before := noticeChanges(t, store)
	hint, err = service.ClaimTimeoutHint(t.Context(), reply.RequestID)
	if err != nil || hint != nil {
		t.Fatalf("second timeout: %+v %v", hint, err)
	}
	requireNoNoticeWrites(t, store, before)
	_, hint, err = service.SubmitResponseWithHint(t.Context(), reply, nil)
	if err != nil || hint == nil || hint.Kind != core.HintReply {
		t.Fatalf("late reply: %+v %v", hint, err)
	}
}

func TestNoticeTerminalRepeatDoesNotWrite(t *testing.T) {
	parallelStorageFixture(t)
	store, service, _, reply, _ := noticeFixture(t, false)
	_, hint, err := service.SubmitResponseWithHint(t.Context(), reply, nil)
	if err != nil || hint == nil {
		t.Fatalf("reply: %+v %v", hint, err)
	}
	if err := service.SettleHint(t.Context(), *hint, core.WakeUncertain); err != nil {
		t.Fatal(err)
	}
	before := noticeChanges(t, store)
	if err := service.SettleHint(t.Context(), *hint, core.WakeSent); err == nil {
		t.Fatal("settled an uncertain notice again")
	}
	notice, err := service.ReadNotification(t.Context(), reply.RequestID)
	if err != nil || notice == nil || notice.Reply != core.WakeUncertain {
		t.Fatalf("terminal state: %+v %v", notice, err)
	}
	requireNoNoticeWrites(t, store, before)
}

func TestNoticeFinalWinsTimeoutWithoutWrite(t *testing.T) {
	parallelStorageFixture(t)
	store, service, clock, reply, _ := noticeFixture(t, false)
	if _, err := service.SubmitResponse(t.Context(), reply); err != nil {
		t.Fatal(err)
	}
	notice, err := service.ReadNotification(t.Context(), reply.RequestID)
	if err != nil || notice == nil || notice.Reply != core.WakeNotAttempted {
		t.Fatalf("legacy reply claimed a hint: %+v %v", notice, err)
	}
	clock.ms = 11_000
	before := noticeChanges(t, store)
	hint, err := service.ClaimTimeoutHint(t.Context(), reply.RequestID)
	if err != nil || hint != nil {
		t.Fatalf("final already present: %+v %v", hint, err)
	}
	requireNoNoticeWrites(t, store, before)
}

func TestNoticeDeliveredWaitLeavesAttentionUnread(t *testing.T) {
	parallelStorageFixture(t)
	_, service, _, reply, _ := noticeFixture(t, true)
	_, hint, err := service.SubmitResponseWithHint(t.Context(), reply, nil)
	if err != nil || hint != nil {
		t.Fatalf("active waiter: %+v %v", hint, err)
	}
	hint, err = service.FinishWaitWithHint(t.Context(), inboxRequest(reply.RequestID).AttemptID, true)
	if err != nil || hint != nil {
		t.Fatalf("delivered wait: %+v %v", hint, err)
	}
	notice, err := service.ReadNotification(t.Context(), reply.RequestID)
	if err != nil || notice == nil || !notice.Observed || notice.Reply != core.WakeNotAttempted {
		t.Fatalf("observed wait: %+v %v", notice, err)
	}
	item, err := service.ShowX(t.Context(), "sender", core.XOutgoing, reply.RequestID)
	if err != nil || item.Exchange.Acknowledged {
		t.Fatalf("wait acknowledged X: %+v %v", item, err)
	}
}

func TestNoticeAnswerPreflightAndWaiterFence(t *testing.T) {
	parallelStorageFixture(t)
	store, service, _, reply, policy := noticeFixture(t, true)
	originator := core.IdentityID("sender")
	in := core.AnswerRequest{Recipient: "receiver", Originator: &originator, Body: reply.Body}
	before := noticeChanges(t, store)
	id, err := service.ResolveAnswerNoticeTarget(t.Context(), in)
	if err != nil || id != reply.RequestID {
		t.Fatalf("answer target: %q %v", id, err)
	}
	requireNoNoticeWrites(t, store, before)
	in.RequestID = &id
	policy.TimeoutMs++
	answer, hint, err := service.AnswerWithHint(t.Context(), in, &core.GoneWaiter{RequestID: id, Policy: policy})
	if err != nil || hint != nil || answer.Final.Body != reply.Body {
		t.Fatalf("stale waiter proof: %+v %+v %v", answer, hint, err)
	}
	hint, err = service.FinishWaitWithHint(t.Context(), inboxRequest(id).AttemptID, false)
	if err != nil || hint == nil || hint.Kind != core.HintReply {
		t.Fatalf("first released wait: %+v %v", hint, err)
	}
	before = noticeChanges(t, store)
	hint, err = service.FinishWaitWithHint(t.Context(), inboxRequest(id).AttemptID, false)
	if err != nil || hint != nil {
		t.Fatalf("replayed release: %+v %v", hint, err)
	}
	requireNoNoticeWrites(t, store, before)
}

func TestNoticeEnqueuePublishesPolicyAndAttentionTogether(t *testing.T) {
	parallelStorageFixture(t)
	store, service, _ := seedRequestService(t)
	ctx := t.Context()
	// At attention insertion time the exact policy must already be visible
	// within the same transaction.
	if _, err := store.db.ExecContext(ctx, `CREATE TRIGGER expect_notice_policy BEFORE INSERT ON request_recipient_attention_identities
		WHEN NOT EXISTS(SELECT 1 FROM request_notifications WHERE request_id='req_abcdef01-0000-4000-8000-000000000001')
		BEGIN SELECT RAISE(ABORT, 'notice policy absent'); END`); err != nil {
		t.Fatal(err)
	}
	in := inboxRequest(noticeTestID)
	policy := core.NotificationPolicy{DeadlineMs: 10_000, TimeoutMs: 1}
	if _, err := service.EnqueueWithNotifications(ctx, in, policy); err != nil {
		t.Fatal(err)
	}
	policy.TimeoutMs = 0
	in = inboxRequest("invalid-policy")
	if _, err := service.EnqueueWithNotifications(ctx, in, policy); err == nil {
		t.Fatal("invalid policy queued a request")
	}
	var count uint64
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM request_attempts WHERE request_id=?", in.RequestID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("invalid policy persisted request: %d %v", count, err)
	}
}

func TestNoticeDigestHoldsReplyAndTimeoutIndependently(t *testing.T) {
	parallelStorageFixture(t)
	store := holdStorageFixture(t)
	ctx := t.Context()
	service := NewRequestService(store, &requestClock{ms: 10_000})
	in := holdRequest()
	in.Originator.IdentityID, in.Recipient, in.Route.Recipient = in.Recipient, in.Originator.IdentityID, in.Originator.IdentityID
	in.Wait = false
	prepared, err := service.EnqueueWithNotifications(ctx, in, core.NotificationPolicy{DeadlineMs: 10_000, TimeoutMs: 1000})
	if err != nil || prepared.DigestUntilMs != nil {
		t.Fatalf("queue: %+v %v", prepared, err)
	}
	if hint, err := service.ClaimTimeoutHint(ctx, in.RequestID); err != nil || hint != nil {
		t.Fatalf("held timeout: %+v %v", hint, err)
	}
	if _, hint, err := service.SubmitResponseWithHint(ctx, core.SubmitResponse{RequestID: in.RequestID, Receipt: prepared.Receipt, Body: "result"}, nil); err != nil || hint != nil {
		t.Fatalf("held reply: %+v %v", hint, err)
	}
	var kinds string
	if err := store.db.QueryRowContext(ctx, `SELECT group_concat(source||':'||kind, ',') FROM
		(SELECT source,kind FROM focus_items WHERE request_id=? ORDER BY sequence)`, in.RequestID).Scan(&kinds); err != nil ||
		kinds != "timeout:fyi,result:result" {
		t.Fatalf("held notice kinds: %q %v", kinds, err)
	}
	item, err := service.ShowX(ctx, bindingOwnerID, core.XOutgoing, in.RequestID)
	if err != nil || item.Exchange.Acknowledged {
		t.Fatalf("Digest admission acknowledged X: %+v %v", item, err)
	}
	in = optIntoRequestHold(holdRequest())
	in.RequestID, in.AttemptID = "digest-held", "digest-held-attempt"
	// Native request/service.rs:380-393: the incoming hold stores the sender's
	// notification inside the prepare transaction, always without a waiter,
	// even when the caller meant to wait (digest-delivery.test.ts "queues
	// ordinary talk without input or waiter": waiter_pid is null).
	waiting := core.NotificationPolicy{DeadlineMs: 10_000, TimeoutMs: 1000,
		Waiter: &core.ProcessIncarnation{PID: 4242, StartIdentity: "waiter-start"}}
	prepared, err = service.EnqueueWithNotifications(ctx, in, waiting)
	if err != nil || prepared.DigestUntilMs == nil {
		t.Fatalf("Digest queue: %+v %v", prepared, err)
	}
	notice, err := service.ReadNotification(ctx, in.RequestID)
	if err != nil || notice == nil || notice.Policy.Waiter != nil || notice.Policy.DeadlineMs != 10_000 ||
		notice.Policy.TimeoutMs != 1000 || notice.Reply != core.WakeNotAttempted || notice.Timeout != core.WakeNotAttempted {
		t.Fatalf("a Digest-held request keeps one waiterless notification: %+v %v", notice, err)
	}
}

func TestNoticeContextDoesNotReturnShadowedPrefix(t *testing.T) {
	parallelStorageFixture(t)
	_, service, _, reply, _ := noticeFixture(t, false)
	in := inboxRequest(core.RequestID(strings.TrimPrefix(string(reply.RequestID), "req_")[:8]))
	if _, err := service.Enqueue(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	context, err := service.ReadNoticeContext(t.Context(), reply.RequestID, false)
	if err != nil || context == nil || context.ResultID != reply.RequestID || context.Reply != nil {
		t.Fatalf("shadowed prefix: %+v %v", context, err)
	}
}

func TestQuietReplyWithNoDigestWaitsForCompanion(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	service := NewRequestService(store, &requestClock{ms: 10_000})
	in := holdRequest()
	in.Wait = false

	// Native hold_originator_notice also bypasses the person replier gate.
	if _, err := store.db.ExecContext(ctx, "INSERT INTO identity_metadata VALUES (?, 'user', 'true')", *in.Recipient); err != nil {
		t.Fatal(err)
	}
	reply := enqueueQuietReplyFixture(t, service, in)
	first, hint, err := service.SubmitQuietResponseWithHint(ctx, reply, nil)
	if err != nil || hint != nil || first.Body != reply.Body {
		t.Fatalf("quiet final: %+v %+v %v", first, hint, err)
	}
	var marked bool
	if err := store.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM quiet_responses WHERE request_id=?)", reply.RequestID).
		Scan(&marked); err != nil || !marked {
		t.Fatalf("quiet marker: %t %v", marked, err)
	}
	if notice, err := service.ReadNotification(ctx, reply.RequestID); err != nil || notice == nil || notice.Reply != core.WakeNotAttempted {
		t.Fatalf("quiet final changed reply transport state: %+v %v", notice, err)
	}
	before := noticeChanges(t, store)
	replayed, hint, err := service.SubmitResponseWithHint(ctx, reply, nil)
	if err != nil || hint != nil || replayed.Body != first.Body || replayed.SubmittedAtMs != first.SubmittedAtMs {
		t.Fatalf("ordinary replay of quiet final: %+v %+v %v", replayed, hint, err)
	}
	query := core.DigestDueQuery{IdentityID: *in.Originator.IdentityID, NowMs: 10_000}
	if wakes, err := store.DigestHeldWakes(ctx, query); err != nil || wakes {
		t.Fatalf("quiet-only idle wake: %t %v", wakes, err)
	}
	requireNoNoticeWrites(t, store, before)
	requireQuietBoundary(t, store, query.IdentityID, query.NowMs)
	requireQuietKept(t, store, query.IdentityID, in.RequestID)
}

// requireQuietKept checks that these quiet results still go along with the
// member's next checklist, although nothing waits for them.
func requireQuietKept(t *testing.T, store *Storage, id core.IdentityID, want ...core.RequestID) {
	t.Helper()
	var got []core.RequestID
	err := store.transact(t.Context(), true, func(r records) error {
		items, err := digestItems(r, "i.identity_id=?1 AND i.checklist_id IS NULL AND "+digestQuiet+" ORDER BY i.sequence", id)
		for _, item := range items {
			got = append(got, item.RequestID)
		}
		return err
	})
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("kept quiet results %v, want %v: %v", got, want, err)
	}
}

func TestQuietReplyJoinsOrdinaryHeldReplyWithoutChangingReplay(t *testing.T) {
	parallelStorageFixture(t)
	store := holdStorageFixture(t)
	ctx := t.Context()
	service := NewRequestService(store, &requestClock{ms: 10_000})
	in := holdRequest()
	in.Originator.IdentityID, in.Recipient, in.Route.Recipient = in.Recipient, in.Originator.IdentityID, in.Originator.IdentityID
	in.Wait = false
	quiet := enqueueQuietReplyFixture(t, service, in)
	if _, hint, err := service.SubmitQuietResponseWithHint(ctx, quiet, nil); err != nil || hint != nil {
		t.Fatalf("quiet final: %+v %v", hint, err)
	}
	query := core.DigestDueQuery{IdentityID: *in.Originator.IdentityID, NowMs: 10_000}
	if wakes, err := store.DigestHeldWakes(ctx, query); err != nil || wakes {
		t.Fatalf("quiet final opened delivery: %t %v", wakes, err)
	}

	in.RequestID, in.AttemptID = noticeTestID, core.AttemptID("a_"+string(noticeTestID))
	ordinary := enqueueQuietReplyFixture(t, service, in)
	if _, hint, err := service.SubmitResponseWithHint(ctx, ordinary, nil); err != nil || hint != nil {
		t.Fatalf("ordinary held final: %+v %v", hint, err)
	}
	// Once the hold expires, the ordinary reply can carry the quiet one.
	stats, err := store.ReadStats(ctx, core.DigestIdentityQuery{IdentityIDs: []core.IdentityID{query.IdentityID}, NowMs: 30001})
	if err != nil || len(stats) != 1 || stats[0].HeldCount != 1 || stats[0].DueCount != 1 {
		t.Fatalf("mixed idle batch: %+v %v", stats, err)
	}
	before := noticeChanges(t, store)
	if _, hint, err := service.SubmitQuietResponseWithHint(ctx, ordinary, nil); err != nil || hint != nil {
		t.Fatalf("quiet replay of ordinary final: %+v %v", hint, err)
	}
	if wakes, err := store.DigestHeldWakes(ctx, query); err != nil || wakes {
		t.Fatalf("held companion opened a delivery before release: %t %v", wakes, err)
	}
	query.NowMs = 30001
	if wakes, err := store.DigestHeldWakes(ctx, query); err != nil || !wakes {
		t.Fatalf("ordinary held final did not open a delivery: %t %v", wakes, err)
	}
	page, err := store.ReadChecklist(ctx, core.DigestChecklistQuery{IdentityID: query.IdentityID, NowMs: query.NowMs, Limit: 128})
	if err != nil || len(page.Items) != 1 || page.Items[0].RequestID != ordinary.RequestID {
		t.Fatalf("held list: %+v %v", page, err)
	}
	requireQuietKept(t, store, query.IdentityID, quiet.RequestID)
	requireNoNoticeWrites(t, store, before)
}

func enqueueQuietReplyFixture(t *testing.T, service *RequestService, in core.PrepareRequest) core.SubmitResponse {
	t.Helper()
	prepared, err := service.EnqueueWithNotifications(t.Context(), in, core.NotificationPolicy{DeadlineMs: 11_000, TimeoutMs: 1000})
	if err != nil || prepared.DigestUntilMs != nil {
		t.Fatalf("enqueued attempt: %+v %v", prepared, err)
	}
	return core.SubmitResponse{RequestID: in.RequestID, Receipt: prepared.Receipt, Body: "Done"}
}

func TestQuietReplyWaitsForEligibleCompanion(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	store := holdStorageFixture(t)
	clock := &requestClock{ms: 10000}
	service := NewRequestService(store, clock)
	in := holdRequest()
	in.Originator.IdentityID, in.Recipient, in.Route.Recipient = in.Recipient, in.Originator.IdentityID, in.Originator.IdentityID
	in.Wait = false
	quiet := enqueueQuietReplyFixture(t, service, in)
	if _, _, err := service.SubmitQuietResponseWithHint(ctx, quiet, nil); err != nil {
		t.Fatal(err)
	}
	held, err := store.ReadStats(ctx, core.DigestIdentityQuery{IdentityIDs: []core.IdentityID{bindingOwnerID}, NowMs: 10000})
	if err != nil || len(held) != 1 || held[0].HeldCount != 0 || held[0].DueCount != 0 || held[0].NextEligibleAtMs != nil {
		t.Fatalf("quiet-only policy: %+v %v", held, err)
	}
	// Keep the policy active through the low deadline. With a lapsed
	// policy the announcement would be eligible for direct delivery.
	editResumeFixture(t, store, "UPDATE focus_policies SET until_ms=610000 WHERE identity_id=?", bindingOwnerID)
	clock.ms = 21000
	// The quiet reply can join a batch but cannot open it by itself.
	if due, err := store.MarkDue(ctx, core.DigestDueQuery{IdentityID: bindingOwnerID, NowMs: 21000}); err != nil || due != (core.DigestDue{}) {
		t.Fatalf("mark quiet reply due: %+v %v", due, err)
	}
	low := optIntoRequestHold(holdRequest())
	low.RequestID, low.AttemptID = noticeTestID, core.AttemptID("a_"+string(noticeTestID))
	low.Wait, low.Kind = false, core.RequestKindAnnouncement
	low.DeliveryPolicy.Priority, low.DeliveryPolicy.LowMaxWaitMs = "low", 600000-uint64(clock.ms)
	if p, err := service.Enqueue(ctx, low); err != nil || p.DigestUntilMs == nil || *p.DigestUntilMs != 600000 {
		t.Fatalf("low: %+v %v", p, err)
	}
	for _, tc := range []struct{ at, due uint64 }{{599999, 0}, {600000, 1}} {
		stats, err := store.ReadStats(ctx, core.DigestIdentityQuery{IdentityIDs: []core.IdentityID{bindingOwnerID}, NowMs: tc.at})
		if err != nil || len(stats) != 1 || stats[0].HeldCount != 1 || stats[0].DueCount != tc.due || stats[0].NextEligibleAtMs == nil || *stats[0].NextEligibleAtMs != 600000 {
			t.Fatalf("stats at %d: %+v %v", tc.at, stats, err)
		}
		if wakes, err := store.DigestHeldWakes(ctx, core.DigestDueQuery{IdentityID: bindingOwnerID, NowMs: tc.at}); err != nil || wakes != (tc.due > 0) {
			t.Errorf("wake at %d: %t %v", tc.at, wakes, err)
		}
	}
	page, err := store.ClaimableItems(ctx, core.DigestClaimableQuery{IdentityID: bindingOwnerID, Opportunity: core.DigestOpportunityTurnBoundary, Limit: 128, NowMs: 599999})
	if err != nil || len(page.Items) != 2 || page.Items[0].RequestID != quiet.RequestID || page.Items[1].RequestID != low.RequestID {
		t.Fatalf("recipient turn should release low with quiet reply: %+v %v", page, err)
	}
	// A marker alone cannot turn the low announcement into a released summary.
	if _, err := store.db.ExecContext(ctx, "INSERT INTO orchestration_pending_wakes(identity_id,released_classes,released_at_ms) VALUES (?,1,?)", bindingOwnerID, 599999); err != nil {
		t.Fatal(err)
	}
	if wakes, err := store.DigestHeldWakes(ctx, core.DigestDueQuery{IdentityID: bindingOwnerID, NowMs: 599999}); err != nil || wakes {
		t.Fatalf("marker bypassed eligibility: %t %v", wakes, err)
	}
	if pending, err := store.WakePending(ctx, bindingOwnerID); err != nil || !pending {
		t.Fatalf("preflight consumed marker: %t %v", pending, err)
	}

}

func requireQuietBoundary(t *testing.T, store *Storage, id core.IdentityID, now uint64) {
	t.Helper()
	op := core.DigestOpportunityTurnBoundary
	if page, err := store.ClaimableItems(t.Context(), core.DigestClaimableQuery{IdentityID: id, Opportunity: op, NowMs: now, Limit: 128}); err != nil || len(page.Items) != 0 || page.Total != 0 {
		t.Fatalf("unexpected preview: %+v %v", page, err)
	}
	if claim, err := store.Claim(t.Context(), core.DigestClaim{IdentityID: id, NowMs: now, Opportunity: op, Kind: core.DigestProjectionFull, ChecklistID: digestTestNext, AttemptToken: digestTestNextToken}); err != nil || claim != nil {
		t.Fatalf("unexpected quiet-only claim: %+v %v", claim, err)
	}
}

func TestDigestConfirmationDelivery(t *testing.T) {
	parallelStorageFixture(t)
	for _, tc := range []struct {
		name        string
		quiet, idle bool
	}{
		{"ordinary alone", false, false}, {"mixed Stop", true, false}, {"unconfirmed idle", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			store := holdStorageFixture(t)
			service := NewRequestService(store, &requestClock{ms: 10000})
			in := holdRequest()
			in.Originator.IdentityID, in.Recipient, in.Route.Recipient = in.Recipient, in.Originator.IdentityID, in.Originator.IdentityID
			in.Wait = false
			var want []core.RequestID
			if tc.quiet {
				quiet := enqueueQuietReplyFixture(t, service, in)
				if _, _, err := service.SubmitQuietResponseWithHint(ctx, quiet, nil); err != nil {
					t.Fatal(err)
				}
				want = append(want, quiet.RequestID)
			}
			in.RequestID, in.AttemptID = noticeTestID, core.AttemptID("a_"+string(noticeTestID))
			ordinary := enqueueQuietReplyFixture(t, service, in)
			if _, _, err := service.SubmitResponseWithHint(ctx, ordinary, nil); err != nil {
				t.Fatal(err)
			}
			want = append(want, ordinary.RequestID)
			const now = 30001
			op := core.DigestOpportunityTurnBoundary
			if tc.idle {
				op = core.DigestOpportunityIdle
			}
			preview := core.DigestClaimableQuery{IdentityID: bindingOwnerID, Opportunity: op, Limit: 128, NowMs: now}
			page, err := store.ClaimableItems(ctx, preview)
			if err != nil || len(page.Items) != len(want) {
				t.Fatalf("preview: %+v %v", page, err)
			}
			q := core.DigestClaim{IdentityID: bindingOwnerID, Opportunity: op, Kind: core.DigestProjectionFull, ChecklistID: digestTestChecklist, AttemptToken: digestTestToken, NowMs: now}
			if tc.quiet && !tc.idle {
				preview.Limit = 1
				if short, err := store.ClaimableItems(ctx, preview); err != nil || len(short.Items) != 1 || short.Items[0].RequestID != ordinary.RequestID {
					t.Fatalf("small page stalled the opener: %+v %v", short, err)
				}
				q.ThroughLimit = &page.Items[0].Sequence
				if claim, err := store.Claim(ctx, q); err != nil || claim != nil {
					t.Fatalf("quiet prefix claim: %+v %v", claim, err)
				}
				q.ThroughLimit = nil
			}
			claim, err := store.Claim(ctx, q)
			if err != nil || claim == nil {
				t.Fatalf("claim: %+v %v", claim, err)
			}
			batch, err := store.ReadChecklist(ctx, core.DigestChecklistQuery{IdentityID: bindingOwnerID, ChecklistID: &claim.ID, NowMs: now, Limit: 128})
			if err != nil || len(batch.Items) != len(want) {
				t.Fatalf("batch: %+v %v", batch, err)
			}
			for n, id := range want {
				if batch.Items[n].RequestID != id || page.Items[n].RequestID != id {
					t.Fatalf("item %d: %+v %+v", n, page.Items, batch.Items)
				}
			}
			if changed, err := store.Settle(ctx, core.DigestSettlement{IdentityID: bindingOwnerID, ChecklistID: claim.ID, AttemptToken: q.AttemptToken, Outcome: core.DigestStateDelivered, NowMs: now + 1}); err != nil || !changed {
				t.Fatalf("settle %t %v", changed, err)
			}
			if tc.idle {
				var revision uint64
				if err := store.db.QueryRowContext(ctx, "SELECT attention_revision FROM request_attempts WHERE request_id=?", ordinary.RequestID).Scan(&revision); err != nil {
					t.Fatal(err)
				}
				if _, err := service.AckX(ctx, bindingOwnerID, core.XOutgoing, ordinary.RequestID, revision); err != nil {
					t.Fatal(err)
				}
			}
			requireQuietBoundary(t, store, bindingOwnerID, now+2)
			held, err := store.ReadChecklist(ctx, core.DigestChecklistQuery{IdentityID: bindingOwnerID, NowMs: now + 2, Limit: 128})
			if err != nil || len(held.Items) != 0 {
				t.Fatalf("remaining: %+v %v", held, err)
			}
			if tc.idle {
				requireQuietKept(t, store, bindingOwnerID, want[0])
			}
		})
	}
}
