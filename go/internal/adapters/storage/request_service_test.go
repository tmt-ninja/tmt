package storage

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type requestClock struct{ ms int64 }

func (c *requestClock) NowMs() int64 { return c.ms }

func seedRequestService(t testing.TB) (*Storage, *RequestService, *requestClock) {
	t.Helper()
	store := testStorage(t)
	clock := &requestClock{ms: 10_000}
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		for _, id := range []core.IdentityID{"sender", "receiver", "other"} {
			if err := tx.Identities().Insert(core.Identity{
				ID: id, Name: core.Name(id), CanonicalName: string(id), Lifetime: core.LifetimeSaved,
			}, uint64(clock.ms)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return store, NewRequestService(store, clock), clock
}

func inboxRequest(id core.RequestID) core.PrepareRequest {
	from, to := core.IdentityID("sender"), core.IdentityID("receiver")
	return core.PrepareRequest{
		RequestID: id, AttemptID: core.AttemptID("a_" + string(id)), Kind: core.RequestKindRequest,
		Origin: core.RequestOriginPerson, Originator: core.Originator{Kind: core.OriginatorExplicit, IdentityID: &from},
		Route: core.RequestRoute{Kind: core.RequestRouteInbox, Recipient: &to}, Recipient: &to,
		Message: "prompt 😺\x00\r\n ", ExpiresAtMs: 11_000, RetentionDays: 1, Wait: true,
	}
}

func TestLowRequestRetainsDeadlineAndReply(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	store := holdStorageFixture(t)
	service := NewRequestService(store, &requestClock{ms: 21_000})
	in := optIntoRequestHold(holdRequest())
	in.DeliveryPolicy.Priority = "low"
	for _, invalid := range []uint64{0, 29_999, 3_600_001} {
		in.DeliveryPolicy.LowMaxWaitMs = invalid
		if _, err := service.Enqueue(ctx, in); err == nil {
			t.Fatalf("accepted invalid wait %d", invalid)
		}
	}
	in.DeliveryPolicy.LowMaxWaitMs = 30_001
	for _, priority := range []string{"", "normal", "urgent"} {
		in.DeliveryPolicy.Priority = priority
		if _, err := service.Enqueue(ctx, in); err == nil {
			t.Fatalf("accepted wait with priority %q", priority)
		}
	}
	in.DeliveryPolicy.Priority = "low"
	p, err := service.Enqueue(ctx, in)
	if err != nil || p.Receipt == "" || p.DigestUntilMs == nil || *p.DigestUntilMs != 51_001 {
		t.Fatalf("low preparation: %+v, %v", p, err)
	}
	var deadline uint64
	if err := store.db.QueryRowContext(ctx, "SELECT eligible_ms FROM digest_priorities WHERE request_id=? AND effective='low'", in.RequestID).Scan(&deadline); err != nil || deadline != 51_001 {
		t.Fatalf("stored deadline %d, %v", deadline, err)
	}
	reply, err := service.SubmitResponse(ctx, core.SubmitResponse{RequestID: in.RequestID, Receipt: p.Receipt, Body: "checked"})
	if err != nil || reply.Body != "checked" {
		t.Fatalf("reply: %+v, %v", reply, err)
	}
}

func paneRequest(id core.RequestID) core.PrepareRequest {
	in := inboxRequest(id)
	in.Route = core.RequestRoute{Kind: core.RequestRoutePane, Pane: &core.RequestEndpoint{
		Server: core.ServerEvidence{Host: "tmux", ID: "server", Socket: "/tmp/fixture.sock", PID: 123, StartTime: "start"},
		PaneID: "%42", PanePID: 456,
	}}
	return in
}

func requireRequestFailure(t *testing.T, err error, code string, status int) *core.RequestFailure {
	t.Helper()
	var failure *core.RequestFailure
	if !errors.As(err, &failure) || failure.Code != code || failure.Status != status {
		t.Fatalf("request failure = %+v (%v), want %s (%d)", failure, err, code, status)
	}
	return failure
}

func TestRequestServiceKeepsLateFinalUnread(t *testing.T) {
	parallelStorageFixture(t)
	store, service, clock := seedRequestService(t)
	ctx := t.Context()
	in := inboxRequest("req_abcdef01-0000-4000-8000-000000000001")
	prepared, err := service.Enqueue(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := service.ListX(ctx, core.XQuery{Identity: "sender", Direction: core.XOutgoing})
	if err != nil || len(out.Items) != 1 || out.Items[0].Delivery != core.AttemptQueued {
		t.Fatalf("outgoing = %+v, %v", out, err)
	}
	original := out.Items[0].Revision
	incoming, err := service.ShowX(ctx, "receiver", core.XIncoming, in.RequestID)
	if err != nil || incoming.Prompt == nil || *incoming.Prompt != in.Message ||
		incoming.Receipt == nil || *incoming.Receipt != prepared.Receipt || incoming.PromptExpiresAtMs == nil ||
		incoming.Exchange.Mode != "request" || incoming.Exchange.DigestKind != "fyi" || incoming.Exchange.Urgent {
		t.Fatalf("incoming detail = %+v, %v", incoming, err)
	}
	ack, err := service.AckX(ctx, "receiver", core.XIncoming, in.RequestID, incoming.Exchange.Revision)
	if err != nil || !ack.Changed {
		t.Fatalf("incoming ack = %+v, %v", ack, err)
	}
	inbox, err := service.Inbox(ctx, core.InboxQuery{Recipient: "receiver"})
	if err != nil || len(inbox.Items) != 1 || inbox.Items[0].Preview == nil || *inbox.Items[0].Preview != in.Message {
		t.Fatalf("acknowledging incoming removed the open request: %+v, %v", inbox, err)
	}
	through, err := service.AckAllX(ctx, "sender", core.XOutgoing)
	if err != nil || through != original {
		t.Fatalf("outgoing ackall = %d, %v", through, err)
	}
	clock.ms += int64(core.RequestMinExpiryMs) + 10
	if err := service.ReleaseWait(ctx, prepared.AttemptID); err != nil {
		t.Fatal(err)
	}
	body := " exact 🔎\x00\r\n "
	final, err := service.SubmitResponse(ctx, core.SubmitResponse{RequestID: in.RequestID, Receipt: prepared.Receipt, Body: body})
	if err != nil || final.Body != body || final.BodyBytes != uint64(len(body)) || final.SubmittedAtMs != uint64(clock.ms) {
		t.Fatalf("late final = %+v, %v", final, err)
	}
	resolved, result, err := service.ResultByPrefix(ctx, "ABCDEF01")
	if err != nil || resolved != in.RequestID || result.Status != core.ResponseAvailable || result.Final == nil || result.Final.Body != body {
		t.Fatalf("result = %q, %+v, %v", resolved, result, err)
	}
	out, err = service.ListX(ctx, core.XQuery{Identity: "sender", Direction: core.XOutgoing})
	if err != nil || len(out.Items) != 1 || out.Items[0].Revision <= original || out.Items[0].Acknowledged ||
		out.Items[0].Final.Status != core.FinalRetained || out.Items[0].Final.Response != nil {
		t.Fatalf("late final must be unread and metadata-only in list: %+v, %v", out, err)
	}
	_, err = service.AckX(ctx, "sender", core.XOutgoing, in.RequestID, original)
	requireRequestFailure(t, err, "X_REVISION_CONFLICT", 5)
	notices, err := service.ListX(ctx, core.XQuery{Identity: "sender", Direction: core.XIncoming})
	if err != nil || len(notices.Items) != 1 || notices.Items[0].Kind != core.XResponse ||
		notices.Items[0].Sender == nil || *notices.Items[0].Sender != "receiver" {
		t.Fatalf("incoming reply notice = %+v, %v", notices, err)
	}
	clock.ms++
	repeated, err := service.SubmitResponse(ctx, core.SubmitResponse{RequestID: in.RequestID, Receipt: prepared.Receipt, Body: body})
	if err != nil || repeated.SubmittedAtMs != final.SubmittedAtMs {
		t.Fatalf("identical retry changed final: %+v, %v", repeated, err)
	}
	detail, err := service.ShowX(ctx, "sender", core.XOutgoing, in.RequestID)
	if err != nil || detail.Exchange.Revision != out.Items[0].Revision || detail.Exchange.Final.Response == nil ||
		*detail.Exchange.Final.Response != body || detail.Exchange.Acknowledged {
		t.Fatalf("identical retry or read changed attention: %+v, %v", detail, err)
	}
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		a, err := tx.Requests().FindByID(in.RequestID)
		if err == nil && (a == nil || a.WaitActive || a.ResponseSubmittedAtMs == nil) {
			t.Fatalf("durable final marker and release missing: %+v", a)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRequestServiceNativeReplyRejections(t *testing.T) {
	parallelStorageFixture(t)
	_, service, clock := seedRequestService(t)
	ctx := t.Context()
	prepared, err := service.Prepare(ctx, paneRequest("live"))
	if err != nil {
		t.Fatal(err)
	}
	in := core.SubmitResponse{RequestID: prepared.RequestID, Receipt: prepared.Receipt, Body: "final"}
	_, err = service.SubmitResponse(ctx, core.SubmitResponse{RequestID: "live", Receipt: "broken"})
	requireRequestFailure(t, err, "RESPONSE_RECEIPT_INVALID", 1)
	_, err = service.SubmitResponse(ctx, core.SubmitResponse{RequestID: "unknown", Receipt: prepared.Receipt})
	requireRequestFailure(t, err, "RESPONSE_REQUEST_NOT_FOUND", 3)
	wrong := core.EncodeReceipt(in.RequestID, "wrong-attempt", paneRequest("live").Route)
	_, err = service.SubmitResponse(ctx, core.SubmitResponse{RequestID: "live", Receipt: wrong})
	requireRequestFailure(t, err, "RESPONSE_RECEIPT_MISMATCH", 1)
	_, err = service.SubmitResponse(ctx, in)
	requireRequestFailure(t, err, "RESPONSE_STATE_INVALID", 1)
	if err := service.BeginSend(ctx, prepared.AttemptID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.SubmitResponse(ctx, in); err != nil {
		t.Fatal(err)
	}
	in.Body = "conflict"
	_, err = service.SubmitResponse(ctx, in)
	requireRequestFailure(t, err, "RESPONSE_CONFLICT", 5)
	_, err = service.Withdraw(ctx, "sender", in.RequestID, "late")
	requireRequestFailure(t, err, "REQUEST_ALREADY_FINAL", 5)
	clock.ms += int64(core.RetentionDayMs)
	_, err = service.SubmitResponse(ctx, in)
	requireRequestFailure(t, err, "RESPONSE_EXPIRED", 1)

	announcement := inboxRequest("announcement")
	announcement.Kind, announcement.Wait = core.RequestKindAnnouncement, false
	prepared, err = service.Enqueue(ctx, announcement)
	if err != nil || prepared.Receipt != "" {
		t.Fatalf("announcement returned a receipt: %+v, %v", prepared, err)
	}
	receipt := core.EncodeReceipt(announcement.RequestID, announcement.AttemptID, announcement.Route)
	_, err = service.SubmitResponse(ctx, core.SubmitResponse{RequestID: announcement.RequestID, Receipt: receipt})
	requireRequestFailure(t, err, "RESPONSE_NOT_REQUIRED", 1)

	queued, err := service.Enqueue(ctx, inboxRequest("withdraw"))
	if err != nil {
		t.Fatal(err)
	}
	withdrawal, err := service.Withdraw(ctx, "sender", queued.RequestID, " obsolete \n")
	if err != nil || !withdrawal.Changed || withdrawal.Withdrawal.Reason != " obsolete \n" {
		t.Fatalf("withdraw = %+v, %v", withdrawal, err)
	}
	_, err = service.SubmitResponse(ctx, core.SubmitResponse{RequestID: queued.RequestID, Receipt: queued.Receipt})
	requireRequestFailure(t, err, "REQUEST_WITHDRAWN", 5)
	result, err := service.Result(ctx, queued.RequestID)
	if err != nil || result.Status != core.ResponseWithdrawn || result.Withdrawal == nil || *result.Withdrawal != withdrawal.Withdrawal {
		t.Fatalf("withdrawn result = %+v, %v", result, err)
	}
}

func TestResultPrefixUsesNativeBoundsAndBoundedAmbiguity(t *testing.T) {
	parallelStorageFixture(t)
	_, service, _ := seedRequestService(t)
	ctx := t.Context()
	for i := range 7 {
		id := core.RequestID(fmt.Sprintf("req_12345678-0000-4000-8000-%012d", i))
		if _, err := service.Prepare(ctx, paneRequest(id)); err != nil {
			t.Fatal(err)
		}
	}
	_, _, err := service.ResultByPrefix(ctx, "1234567")
	short := requireRequestFailure(t, err, "USAGE_ERROR", 1)
	if short.Message != "Request-ID prefixes require at least 8 hex characters." {
		t.Fatal(short.Message)
	}
	_, _, err = service.ResultByPrefix(ctx, "req_12345678-")
	ambiguous := requireRequestFailure(t, err, "USAGE_ERROR", 1)
	if !strings.HasSuffix(ambiguous.Message, "; …and 2 more") ||
		strings.Count(ambiguous.Message, "req_12345678") != 5 ||
		!strings.HasPrefix(ambiguous.Message, "Request-ID prefix is ambiguous: req_12345678-0000-4000-8000-000000000000") {
		t.Fatal(ambiguous.Message)
	}
	id, result, err := service.ResultByPrefix(ctx, "87654321")
	if err != nil || id != "87654321" || result.Status != core.ResponseUnavailable {
		t.Fatalf("unmatched prefix = %q, %+v, %v", id, result, err)
	}
}

func TestAnswerRequiresUnambiguousRecordedRecipient(t *testing.T) {
	parallelStorageFixture(t)
	_, service, _ := seedRequestService(t)
	ctx := t.Context()
	for _, id := range []core.RequestID{"one", "two"} {
		if _, err := service.Enqueue(ctx, inboxRequest(id)); err != nil {
			t.Fatal(err)
		}
	}
	from := core.IdentityID("sender")
	_, err := service.Answer(ctx, core.AnswerRequest{Recipient: "receiver", Originator: &from, Body: "answer"})
	requireRequestFailure(t, err, "ANSWER_AMBIGUOUS", 1)
	one := core.RequestID("one")
	_, err = service.Answer(ctx, core.AnswerRequest{Recipient: "other", RequestID: &one, Body: "answer"})
	requireRequestFailure(t, err, "X_NOT_FOUND", 3)
	final, err := service.Answer(ctx, core.AnswerRequest{Recipient: "receiver", RequestID: &one, Body: "chosen"})
	if err != nil || final.Final.RequestID != one || final.Final.Body != "chosen" {
		t.Fatalf("explicit answer = %+v, %v", final, err)
	}
	final, err = service.Answer(ctx, core.AnswerRequest{Recipient: "receiver", Originator: &from, Body: "only one left"})
	if err != nil || final.Final.RequestID != "two" || final.Originator.IdentityID == nil || *final.Originator.IdentityID != from {
		t.Fatalf("unique answer = %+v, %v", final, err)
	}
	_, err = service.Answer(ctx, core.AnswerRequest{Recipient: "receiver", Originator: &from})
	requireRequestFailure(t, err, "ANSWER_NOT_WAITING", 3)
}

func TestCaptureReplyDropsExpiredEmptyBatchWithoutExpiringEntries(t *testing.T) {
	parallelStorageFixture(t)
	store, service, clock := seedRequestService(t)
	const cutoff = 10_000
	clock.ms = responseTimelineRetentionMs + cutoff
	ctx := t.Context()
	in := inboxRequest("fresh-reply")
	in.ExpiresAtMs = uint64(clock.ms) + 1000
	prepared, err := service.Enqueue(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	editResumeFixture(t, store, `INSERT INTO capture_batches
		(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,created_ms,closed_ms)
		VALUES('expired','receiver','old-binding','claude','session',1,'start',?1,?1),
			('fresh','receiver','old-binding','claude','session',1,'start',?1+1,?1+1)`, cutoff)
	if _, err := service.SubmitResponse(ctx, core.SubmitResponse{
		RequestID: in.RequestID, Receipt: prepared.Receipt, Body: "answer",
	}); err != nil {
		t.Fatal(err)
	}
	var batch, request string
	var floor bool
	err = store.db.QueryRowContext(ctx, `SELECT
		(SELECT group_concat(id) FROM capture_batches),
		(SELECT group_concat(request_id) FROM capture_entries WHERE kind='reply'),
		EXISTS(SELECT 1 FROM capture_floor)`).Scan(&batch, &request, &floor)
	if err != nil || batch != "fresh" || request != string(in.RequestID) || floor {
		t.Fatalf("batch %q, reply %q, floor %t, %v", batch, request, floor, err)
	}
}

// Native capture_batches.rs::reply, prune maps to first-final storage.
func TestCaptureReplyPrunesExactIdentityAndKeepsReferencedBatch(t *testing.T) {
	parallelStorageFixture(t)
	store, service, clock := seedRequestService(t)
	ctx := t.Context()
	const cutoff = 10_000
	const now = responseTimelineRetentionMs + cutoff
	clock.ms = now - 1
	input := inboxRequest("retained-thread")
	input.ExpiresAtMs = now + 1000
	prepared, err := service.Enqueue(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	editResumeFixture(t, store, "DELETE FROM capture_entries") // This fixture places its own.
	editResumeFixture(t, store, `INSERT INTO capture_batches
		(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,created_ms,closed_ms)
		VALUES('empty','receiver','old-binding','claude','session',1,'start',?1,?1),
			('referenced','receiver','old-binding','claude','session',1,'start',?1,?1),
			('foreign','other','other-binding','claude','session',2,'start',?1,?1)`, cutoff)
	editResumeFixture(t, store, `INSERT INTO capture_entries
		(sequence,identity_id,batch_id,kind,request_id,created_ms)
		VALUES(10,'receiver','empty','input','expired',?1),
			(11,'receiver','referenced','input','retained-thread',?1+1),
			(12,'other','foreign','input','foreign-request',?1)`, cutoff)
	editResumeFixture(t, store, `INSERT INTO capture_floor VALUES('receiver',7),('other',2)`)

	clock.ms = now
	response := core.SubmitResponse{RequestID: input.RequestID, Receipt: prepared.Receipt, Body: "exact"}
	editResumeFixture(t, store, `CREATE TRIGGER refuse_capture_prune BEFORE DELETE ON capture_entries
		WHEN OLD.sequence=10 BEGIN SELECT RAISE(ABORT,'fixture refuses capture prune'); END`)
	if _, err := service.SubmitResponse(ctx, response); err == nil {
		t.Fatal("final committed despite capture prune failure")
	}
	var rows, floor int
	if err := store.db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM request_responses),
		(SELECT through_sequence FROM capture_floor WHERE identity_id='receiver')`).Scan(&rows, &floor); err != nil || rows != 0 || floor != 7 {
		t.Fatalf("capture rollback: finals %d floor %d, %v", rows, floor, err)
	}
	editResumeFixture(t, store, `DROP TRIGGER refuse_capture_prune`)
	if _, err := service.SubmitResponse(ctx, response); err != nil {
		t.Fatal(err)
	}

	var batches, entries, floors string
	if err := store.db.QueryRowContext(ctx, `SELECT
		(SELECT group_concat(id) FROM (SELECT id FROM capture_batches ORDER BY id)),
		(SELECT group_concat(sequence || ':' || batch_id || ':' || kind) FROM
			(SELECT sequence,batch_id,kind FROM capture_entries ORDER BY sequence)),
		(SELECT group_concat(identity_id || ':' || through_sequence) FROM
			(SELECT identity_id,through_sequence FROM capture_floor ORDER BY identity_id))`).
		Scan(&batches, &entries, &floors); err != nil ||
		batches != "foreign,referenced" || entries != "11:referenced:input,12:foreign:input,13:referenced:reply" ||
		floors != "other:2,receiver:10" {
		t.Fatalf("retained capture batches %q, entries %q, floors %q, %v", batches, entries, floors, err)
	}
}

// Maps native requests.rs::delete_retained, requests/flow.rs::prune, and
// requests/digest.rs::prune_settled.
func TestRequestRetentionBatchesFlowAndSettledDigest(t *testing.T) {
	parallelStorageFixture(t)
	store, service, clock := seedRequestService(t)
	ctx := t.Context()
	const bucket = core.ExchangeFlowBucketMs
	const flowHorizon = core.ExchangeFlowMaxWindowMs + bucket
	const now = flowHorizon + bucket
	const settled = now - core.MetadataSettlementFloorMs
	if _, err := service.Enqueue(ctx, inboxRequest("linked-request")); err != nil {
		t.Fatal(err)
	}
	editResumeFixture(t, store, `UPDATE request_attempts SET retention_expires_at_ms=? WHERE request_id='linked-request'`, now+1)
	editResumeFixture(t, store, `INSERT INTO exchange_flow VALUES
		('newer','','result',?,1,0), ('oldest','','result',0,1,0)`, 2*bucket)
	editResumeFixture(t, store, `WITH RECURSIVE ids(n) AS (
		VALUES(0) UNION ALL SELECT n+1 FROM ids WHERE n<100
	) INSERT INTO exchange_flow
		SELECT printf('flow-%03d',n),'','result',?,1,0 FROM ids`, bucket)
	editResumeFixture(t, store, `WITH RECURSIVE ids(n) AS (
		VALUES(0) UNION ALL SELECT n+1 FROM ids WHERE n<100
	) INSERT INTO focus_checklists(id,identity_id,attempt_token,through_sequence,state,created_at_ms)
		SELECT printf('settled-%03d',n),'receiver',printf('token-%03d',n),1,
			CASE WHEN n%2=0 THEN 'delivered' ELSE 'definitely_unsent' END,?
		FROM ids`, settled)
	editResumeFixture(t, store, `INSERT INTO focus_checklists(id,identity_id,attempt_token,through_sequence,state,created_at_ms)
		VALUES('claimed','receiver','claimed',1,'claimed',1),
			('uncertain','receiver','uncertain',1,'uncertain',1),
			('linked','receiver','linked',1,'delivered',1),
			('newer','receiver','newer',1,'delivered',?)`, settled+1)
	editResumeFixture(t, store, `INSERT INTO focus_items(identity_id,request_id,kind,source,created_at_ms,checklist_id)
		VALUES('receiver','linked-request','fyi','incoming',1,'linked')`)

	cleanup := func(id core.RequestID, ms int64) error {
		clock.ms = ms
		input := paneRequest(id)
		input.ExpiresAtMs = uint64(ms) + 1000
		_, err := service.Prepare(ctx, input)
		return err
	}
	count := func(sql string, want int) {
		t.Helper()
		var got int
		if err := store.db.QueryRowContext(ctx, sql).Scan(&got); err != nil || got != want {
			t.Fatalf("%s = %d, %v; want %d", sql, got, err, want)
		}
	}
	if err := cleanup("before-horizon", flowHorizon-1); err != nil {
		t.Fatal(err)
	}
	count("SELECT count(*) FROM exchange_flow WHERE kind='result'", 103)
	editResumeFixture(t, store, `CREATE TRIGGER fixture_abort_digest BEFORE DELETE ON focus_checklists
		BEGIN SELECT RAISE(ABORT, 'fixture refuses retention'); END`)
	if err := cleanup("rolled-back", now); err == nil {
		t.Fatal("Digest pruning failure did not abort the request writer")
	}
	count("SELECT count(*) FROM exchange_flow WHERE kind='result'", 103)
	count("SELECT count(*) FROM request_attempts WHERE request_id='rolled-back'", 0)
	editResumeFixture(t, store, `DROP TRIGGER fixture_abort_digest`)
	if err := cleanup("first-pass", now); err != nil {
		t.Fatal(err)
	}
	// The linked request published an older talk bucket. The native batch
	// counts it toward the same cap as the 102 eligible result buckets.
	count("SELECT count(*) FROM exchange_flow WHERE kind='talk' AND bucket_start_ms=0", 0)
	count("SELECT count(*) FROM exchange_flow WHERE kind='result' AND sender_identity_id NOT IN ('flow-098','flow-099','flow-100','newer')", 0)
	count("SELECT count(*) FROM exchange_flow WHERE kind='result'", 4)
	count("SELECT count(*) FROM focus_checklists WHERE id NOT IN ('claimed','uncertain','linked','newer','settled-100')", 0)
	count("SELECT count(*) FROM focus_checklists", 5)
	if err := cleanup("second-pass", now); err != nil {
		t.Fatal(err)
	}
	count("SELECT count(*) FROM exchange_flow WHERE kind='result' AND sender_identity_id='newer'", 1)
	count("SELECT count(*) FROM exchange_flow WHERE kind='result'", 1)
	count("SELECT count(*) FROM focus_checklists WHERE id IN ('claimed','uncertain','linked','newer')", 4)
	count("SELECT count(*) FROM focus_checklists", 4)
}

func TestRequestRetentionPrunesOnWriteAndPreservesPinnedFinal(t *testing.T) {
	parallelStorageFixture(t)
	store, service, clock := seedRequestService(t)
	ctx := t.Context()

	for _, id := range []core.RequestID{"prepared", "sending"} {
		attempt, err := service.Prepare(ctx, paneRequest(id))
		if err != nil {
			t.Fatal(err)
		}
		if id == "sending" {
			if err := service.BeginSend(ctx, attempt.AttemptID); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, id := range []core.RequestID{"final", "pinned"} {
		attempt, err := service.Enqueue(ctx, inboxRequest(id))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := service.SubmitResponse(ctx, core.SubmitResponse{RequestID: id, Receipt: attempt.Receipt, Body: "retained"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE request_attempts SET keep_reply = 1 WHERE request_id = 'pinned'"); err != nil {
		t.Fatal(err)
	}
	clock.ms += int64(core.RetentionDayMs)
	result, err := service.Result(ctx, "final")
	if err != nil || result.Status != core.ResponseUnavailable {
		t.Fatalf("result at exact body expiry = %+v, %v", result, err)
	}
	var before int
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM request_responses").Scan(&before); err != nil || before != 2 {
		t.Fatalf("read changed physical response state: %d, %v", before, err)
	}
	if _, err := service.Prepare(ctx, paneRequest("triggers-cleanup")); err != nil {
		t.Fatal(err)
	}
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		for id, want := range map[core.RequestID]core.AttemptStatus{
			"prepared": core.AttemptDefinitelyFailed, "sending": core.AttemptUncertain, "final": core.AttemptQueued,
		} {
			a, err := tx.Requests().FindByID(id)
			if err != nil {
				return err
			}
			if a == nil || a.Status != want || a.WaitActive || a.WaitReleasedAtMs == nil {
				t.Fatalf("cleanup %s = %+v, want %s and waiter release", id, a, want)
			}
		}
		unpinned, err := tx.Responses().FindByRequest("final")
		if err != nil {
			return err
		}
		pinned, err := tx.Responses().FindByRequest("pinned")
		if err != nil {
			return err
		}
		if unpinned != nil || pinned == nil {
			t.Fatalf("physical cleanup = %+v unpinned and %+v pinned", unpinned, pinned)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	detail, err := service.ShowX(ctx, "sender", core.XOutgoing, "final")
	if err != nil || detail.Prompt != nil || detail.PromptExpiresAtMs == nil ||
		detail.Exchange.Final.Status != core.FinalExpired || detail.Exchange.Final.SubmittedAtMs == nil {
		t.Fatalf("expired metadata after physical cleanup = %+v, %v", detail, err)
	}
	clock.ms += int64(core.ResponseAcceptanceWindowMs)
	if _, err := service.Prepare(ctx, paneRequest("triggers-metadata-cleanup")); err != nil {
		t.Fatal(err)
	}
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		unpinned, err := tx.Requests().FindByID("final")
		if err != nil {
			return err
		}
		pinned, err := tx.Requests().FindByID("pinned")
		if err != nil {
			return err
		}
		if unpinned != nil || pinned == nil {
			t.Fatalf("metadata cleanup = %+v unpinned and %+v pinned", unpinned, pinned)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestExchangeReadHidesExpiredContentAndMetadataWithoutCleanup(t *testing.T) {
	parallelStorageFixture(t)
	store, service, clock := seedRequestService(t)
	ctx := t.Context()
	in := inboxRequest("req_abcdef01-0000-4000-8000-000000000005")
	prepared, err := service.Enqueue(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	const body = "private fixture final"
	if _, err := service.SubmitResponse(ctx, core.SubmitResponse{RequestID: in.RequestID, Receipt: prepared.Receipt, Body: body}); err != nil {
		t.Fatal(err)
	}

	const promptExpiry, finalExpiry, retentionExpiry = 20_000, 30_000, 40_000
	editResumeFixture(t, store, `UPDATE request_attempts SET message_expires_at_ms=?,retention_expires_at_ms=? WHERE request_id=?`,
		promptExpiry, retentionExpiry, in.RequestID)
	editResumeFixture(t, store, "UPDATE request_responses SET response_expires_at_ms=? WHERE request_id=?", finalExpiry, in.RequestID)
	var before uint64
	if err := store.db.QueryRowContext(ctx, "SELECT value FROM change_cursor WHERE id=1").Scan(&before); err != nil {
		t.Fatal(err)
	}

	query := core.XQuery{Identity: "receiver", Direction: core.XIncoming}
	detail, err := store.ReadRequestHistoryDetail(ctx, in.RequestID, promptExpiry-1)
	if err != nil || detail == nil || detail.Prompt.Message == nil || *detail.Prompt.Message != in.Message ||
		detail.Final.Response == nil || *detail.Final.Response != body {
		t.Fatalf("retained detail before expiry: %+v, %v", detail, err)
	}
	detail, err = store.ReadRequestHistoryDetail(ctx, in.RequestID, promptExpiry)
	if err != nil || detail == nil || detail.Prompt.Status != core.RequestHistoryPromptExpired ||
		detail.Prompt.Message != nil || detail.Prompt.ExpiresAtMs == nil || *detail.Prompt.ExpiresAtMs != promptExpiry ||
		detail.Final.Status != core.FinalRetained {
		t.Fatalf("detail at prompt expiry: %+v, %v", detail, err)
	}
	detail, err = store.ReadRequestHistoryDetail(ctx, in.RequestID, finalExpiry)
	if err != nil || detail == nil || detail.Final.Status != core.FinalExpired || detail.Final.Response != nil ||
		detail.Final.ExpiresAtMs == nil || *detail.Final.ExpiresAtMs != finalExpiry {
		t.Fatalf("detail at final expiry: %+v, %v", detail, err)
	}
	clock.ms = retentionExpiry - 1
	page, err := service.ListX(ctx, query)
	if err != nil || len(page.Items) != 1 || page.Items[0].RequestID != in.RequestID ||
		page.Items[0].Final.Status != core.FinalExpired {
		t.Fatalf("retained incoming metadata before expiry: %+v, %v", page, err)
	}
	clock.ms = retentionExpiry
	page, err = service.ListX(ctx, query)
	if err != nil || len(page.Items) != 0 || page.NextAfter != nil {
		t.Fatalf("incoming list at metadata expiry: %+v, %v", page, err)
	}
	if detail, err := store.ReadRequestHistoryDetail(ctx, in.RequestID, retentionExpiry); err != nil || detail != nil {
		t.Fatalf("request history at metadata expiry: %+v, %v", detail, err)
	}

	// Verify the incoming response is visible before checking its expiry.
	responseQuery := core.XQuery{Identity: "sender", Direction: core.XIncoming}
	clock.ms = retentionExpiry - 1
	page, err = service.ListX(ctx, responseQuery)
	if err != nil || len(page.Items) != 1 || page.Items[0].Kind != core.XResponse {
		t.Fatalf("response attention before metadata expiry: %+v, %v", page, err)
	}
	clock.ms = retentionExpiry
	page, err = service.ListX(ctx, responseQuery)
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("response attention at metadata expiry: %+v, %v", page, err)
	}
	var persistedPrompt, persistedFinal string
	var after uint64
	if err := store.db.QueryRowContext(ctx, `SELECT a.message_text,r.body,(SELECT value FROM change_cursor WHERE id=1)
		FROM request_attempts a JOIN request_responses r ON r.request_id=a.request_id WHERE a.request_id=?`, in.RequestID).
		Scan(&persistedPrompt, &persistedFinal, &after); err != nil || persistedPrompt != in.Message || persistedFinal != body || after != before {
		t.Fatalf("expiry observation changed stored state: cursor %d to %d, %v", before, after, err)
	}
}

func TestCodexCaptureFirstFinalWinsOnItsOwnTurn(t *testing.T) {
	for _, first := range []string{"explicit", "capture"} {
		for _, same := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/same=%t", first, same), func(t *testing.T) {
				store, service, clock := seedRequestService(t)
				ctx := t.Context()
				in := inboxRequest(sendNowID)
				prepared, err := service.Enqueue(ctx, in)
				if err != nil {
					t.Fatal(err)
				}
				const prompt = "delivered request"
				if ok, err := service.StartChecklistReplyCapture(ctx, in.RequestID, prompt); err != nil || !ok {
					t.Fatalf("capture start %t %v", ok, err)
				}
				stop := func(turn, text string) {
					t.Helper()
					c := core.HookPendingCapture{Identity: "receiver", Provider: "codex", Session: "session", Turn: &turn, NowMs: uint64(clock.ms)}
					var seq uint64
					if text != "" {
						c.Response = &core.HookFinalText{Text: text, OriginalBytes: uint64(len(text))}
						seq = 1
					}
					if err := store.transact(ctx, false, func(r records) error { return settleHookPassthrough(r, &c, seq, c.NowMs) }); err != nil {
						t.Fatal(err)
					}
				}
				check := func(state, want string) {
					t.Helper()
					var got string
					if err := store.db.QueryRowContext(ctx, "SELECT state FROM request_passthrough WHERE request_id=?", in.RequestID).Scan(&got); err != nil || got != state {
						t.Fatalf("state=%s want=%s err=%v", got, state, err)
					}
					if err := store.transact(ctx, true, func(r records) error {
						final, err := r.Responses().FindByRequest(in.RequestID)
						if (want == "" && final != nil) || (want != "" && (final == nil || final.Body != want)) {
							t.Fatalf("final=%+v want=%q", final, want)
						}
						return err
					}); err != nil {
						t.Fatal(err)
					}
				}
				stop("previous", "unrelated")
				check("pending", "")
				if err := store.transact(ctx, false, func(r records) error {
					ok, err := bindPassthroughPrompt(r, core.DriverCodex, "receiver", "session", new("answer"), prompt, uint64(clock.ms))
					if !ok {
						t.Fatal("exact prompt was not bound")
					}
					return err
				}); err != nil {
					t.Fatal(err)
				}
				stop("previous", "late")
				stop("answer", "")
				check("bound", "")
				reply := core.SubmitResponse{RequestID: in.RequestID, Receipt: prepared.Receipt, Body: "explicit"}
				hook := "capture"
				if same {
					hook = first
					reply.Body = first
				}
				if first == "explicit" {
					if _, err := service.SubmitResponse(ctx, reply); err != nil {
						t.Fatal(err)
					}
				}
				clock.ms++
				stop("answer", hook)
				check("answered", first)
				if first == "capture" {
					if got, err := service.SubmitResponse(ctx, reply); err != nil || got.Body != first {
						t.Fatalf("late reply %+v %v", got, err)
					}
				}
				reply.Receipt = core.EncodeReceipt(in.RequestID, "wrong", in.Route)
				_, err = service.SubmitResponse(ctx, reply)
				requireRequestFailure(t, err, "RESPONSE_RECEIPT_MISMATCH", 1)
				check("answered", first)
			})
		}
	}
}

func TestTalkRestrictedBeforeStorage(t *testing.T) {
	for _, sending := range []string{"paused", "leads"} {
		t.Run(sending, func(t *testing.T) {
			store, service, input := roomDispatchFixture(t)
			editResumeFixture(t, store, "INSERT INTO orchestration_settings VALUES (1,9,'UTC')")
			editResumeFixture(t, store, `INSERT INTO orchestration_plans(id,name,revision,priority,enabled,schedule,fields)
 VALUES (?,'Outbound',1,1,1,'{"kind":"always"}',?)`, orchPlanID, `{"sending":"`+sending+`","talkLimit":1}`)
			editResumeFixture(t, store, `INSERT INTO orchestration_plan_targets(plan_id,position,target) VALUES (?,0,'{"kind":"all"}')`, orchPlanID)
			to := bindingOtherID
			req := inboxRequest("req_abcdef01-0000-4000-8000-000000000001")
			req.Originator = input.Originator
			req.Recipient, req.Route.Recipient = &to, &to
			for range 2 {
				_, err := service.Enqueue(t.Context(), req)
				requireRequestFailure(t, err, "ORCH_ROUTE_RESTRICTED", 5)
			}
			assertDispatchRows(t, store, 0, 0)
			block, err := store.ReadJournal(t.Context(), core.OrchJournalQuery{Subject: core.OrchJournalSubject{Kind: core.OrchSubjectIdentity, ID: string(bindingOwnerID)}, NowMs: 10000, Limit: 10})
			if err != nil || len(block.Items) != 1 || block.Items[0].Reason != "route_restricted" || block.Items[0].RecipientID == nil || *block.Items[0].RecipientID != to {
				t.Fatalf("journal %+v %v", block, err)
			}
			editResumeFixture(t, store, "INSERT INTO orchestration_route_grants(from_id,to_id,until_ms) VALUES (?,?,20000)", bindingOwnerID, to)
			if _, err := service.Enqueue(t.Context(), req); err != nil {
				t.Fatal(err)
			}
			assertDispatchRows(t, store, 0, 1)
			check := func(reason string) {
				t.Helper()
				got, err := store.ReadJournal(t.Context(), core.OrchJournalQuery{Subject: core.OrchJournalSubject{Kind: core.OrchSubjectRequest, ID: string(req.RequestID)}, NowMs: 10000, Limit: 10})
				if err != nil || len(got.Items) != 1 || got.Items[0].Reason != reason {
					t.Errorf("want %s, got %+v %v", reason, got, err)
				}
			}
			check("route_grant")
			req.RequestID = "req_abcdef01-0000-4000-8000-000000000002"
			req.AttemptID = "second"
			req.PreambleEvery = 1
			prepared, err := service.Enqueue(t.Context(), req)
			if err != nil || prepared.InjectPreamble || prepared.DigestUntilMs != nil {
				t.Errorf("held: %+v %v", prepared, err)
			}
			check("talk_limit")
			var status core.AttemptStatus
			var wait, cadence bool
			var revision, expires uint64
			err = store.db.QueryRowContext(t.Context(), `SELECT status,wait_active,cadence_reserved,recipient_attention_revision,expires_at_ms
				FROM request_attempts JOIN orchestration_talk_holds USING(request_id) WHERE request_id=?`, req.RequestID).Scan(&status, &wait, &cadence, &revision, &expires)
			if err != nil || status != core.AttemptPrepared || wait || cadence || revision != 0 || expires != 10000+core.RetentionDayMs {
				t.Fatalf("held attempt %s %v %v %d %d %v", status, wait, cadence, revision, expires, err)
			}
		})
	}
}

// BenchmarkExchangeRetention measures writer housekeeping with retained but
// unexpired requests and replies. Keep the same snapshot throughout each run.
func BenchmarkExchangeRetention(b *testing.B) {
	_, service, clock := seedRequestService(b)
	ctx := b.Context()
	clock.ms = core.ExchangeFlowMaxWindowMs + core.ExchangeFlowBucketMs
	for i := range 50 {
		in := inboxRequest(core.RequestID(fmt.Sprintf("retained-%d", i)))
		in.ExpiresAtMs = uint64(clock.ms) + 1000
		prepared, err := service.Enqueue(ctx, in)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := service.SubmitResponse(ctx, core.SubmitResponse{RequestID: in.RequestID, Receipt: prepared.Receipt, Body: "done"}); err != nil {
			b.Fatal(err)
		}
	}
	for _, bench := range []struct {
		name string
		run  func(records, uint64) error
	}{
		{"requests", pruneRequests},
		{"replyTimeline", func(r records, now uint64) error { return pruneCaptureTimeline(r, "receiver", now) }},
	} {
		b.Run(bench.name, func(b *testing.B) {
			b.ReportAllocs()
			if err := service.transact(b.Context(), false, func(r records, now uint64) error {
				for b.Loop() {
					if err := bench.run(r, now); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				b.Fatal(err)
			}
		})
	}
}

func BenchmarkInboxPage(b *testing.B) {
	_, service, _ := seedRequestService(b)
	ctx := b.Context()
	for i := range defaultExchangeLimit + 1 {
		if _, err := service.Enqueue(ctx, inboxRequest(core.RequestID(fmt.Sprintf("page-%03d", i)))); err != nil {
			b.Fatal(err)
		}
	}
	for b.Loop() {
		page, err := service.Inbox(ctx, core.InboxQuery{Recipient: "receiver"})
		if err != nil || !page.More || len(page.Items) != defaultExchangeLimit {
			b.Fatalf("page length %d, more %t, error %v", len(page.Items), page.More, err)
		}
	}
}
