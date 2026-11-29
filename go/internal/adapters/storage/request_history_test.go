package storage

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func readRequestDetail(t *testing.T, store *Storage, id core.RequestID, now uint64) *core.RequestHistoryDetail {
	t.Helper()
	before := noticeChanges(t, store)
	detail, err := store.ReadRequestHistoryDetail(t.Context(), id, now)
	if err != nil {
		t.Fatal(err)
	}
	requireNoNoticeWrites(t, store, before)
	return detail
}

// Native history_preview_is_bounded_unicode_while_detail_preserves_exact_text
// and history_distinguishes_no_reply_missing_final_expired_prompt_and_unknown_pane_read_state.
func TestRequestHistoryDetailRetainsExactBytesAndExpiry(t *testing.T) {
	parallelStorageFixture(t)
	store, service, _ := seedRequestService(t)
	in := inboxRequest("history-detail")
	prepared, err := service.Enqueue(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	const body = "exact answer 🐈\x00\n "
	if _, err := service.SubmitResponse(t.Context(), core.SubmitResponse{
		RequestID: in.RequestID, Receipt: prepared.Receipt, Body: body,
	}); err != nil {
		t.Fatal(err)
	}
	const finalExpiry, retentionExpiry = 10_000 + core.RetentionDayMs, 20_000 + core.RetentionDayMs
	editResumeFixture(t, store, `UPDATE request_attempts SET message_expires_at_ms=20000,retention_expires_at_ms=?,
		keep_reply=1,keep_removed=1,thread_root_request_id='parent'
		WHERE request_id=?`, retentionExpiry, in.RequestID)
	editResumeFixture(t, store, `UPDATE request_recipient_attention_identities SET acknowledged_through=latest_revision
		WHERE identity_id='receiver'`)

	detail := readRequestDetail(t, store, in.RequestID, 19_999)
	if detail == nil || detail.Attempt.RequestID != in.RequestID || detail.Attempt.Route.Kind != core.RequestRouteInbox ||
		!detail.RecipientAcknowledged || !detail.KeepReply || detail.ParentRequestID == nil || *detail.ParentRequestID != "parent" ||
		detail.Mode != "request" || detail.Passthrough != nil ||
		detail.Prompt.Status != core.RequestHistoryPromptRetained ||
		detail.Prompt.Message == nil || *detail.Prompt.Message != in.Message ||
		detail.Prompt.MessageBytes == nil || *detail.Prompt.MessageBytes != uint64(len(in.Message)) ||
		detail.Prompt.ExpiresAtMs == nil || *detail.Prompt.ExpiresAtMs != 20_000 ||
		detail.Final.Status != core.FinalRetained || detail.Final.Response == nil || *detail.Final.Response != body ||
		detail.Final.BodyBytes == nil || *detail.Final.BodyBytes != uint64(len(body)) {
		t.Fatalf("retained request detail: %+v", detail)
	}
	detail = readRequestDetail(t, store, in.RequestID, 20_000)
	if detail == nil || detail.Prompt.Status != core.RequestHistoryPromptExpired || detail.Prompt.Message != nil ||
		detail.Prompt.MessageBytes != nil || detail.Prompt.ExpiresAtMs == nil || *detail.Prompt.ExpiresAtMs != 20_000 ||
		detail.Final.Status != core.FinalRetained {
		t.Fatalf("prompt at expiry: %+v", detail)
	}
	detail = readRequestDetail(t, store, in.RequestID, finalExpiry)
	if detail == nil || detail.Final.Status != core.FinalExpired || detail.Final.Response != nil ||
		detail.Final.BodyBytes != nil || detail.Final.ExpiresAtMs == nil || *detail.Final.ExpiresAtMs != finalExpiry {
		t.Fatalf("final at expiry: %+v", detail)
	}
	for _, id := range []core.RequestID{in.RequestID, "missing"} {
		if detail := readRequestDetail(t, store, id, retentionExpiry); detail != nil {
			t.Fatalf("%s at retention boundary: %+v", id, detail)
		}
	}
	// A scrubbed prompt still carries its native expiry marker.
	editResumeFixture(t, store, "UPDATE request_attempts SET message_text=NULL,message_bytes=NULL WHERE request_id=?", in.RequestID)
	detail = readRequestDetail(t, store, in.RequestID, 19_999)
	if detail == nil || detail.Prompt.Status != core.RequestHistoryPromptExpired ||
		detail.Prompt.Message != nil || detail.Prompt.ExpiresAtMs == nil || *detail.Prompt.ExpiresAtMs != 20_000 {
		t.Fatalf("scrubbed prompt detail: %+v", detail)
	}
	editResumeFixture(t, store, "UPDATE request_attempts SET message_expires_at_ms=NULL WHERE request_id=?", in.RequestID)
	detail = readRequestDetail(t, store, in.RequestID, 19_999)
	if detail == nil || detail.Prompt.Status != core.RequestHistoryPromptUnavailable || detail.Prompt.ExpiresAtMs != nil {
		t.Fatalf("historical prompt markers: %+v", detail)
	}
}

// Native PassthroughCapture::state_at and request_history::item_document.
func TestRequestHistoryDetailProjectsPassthroughWindowsAndAnswer(t *testing.T) {
	parallelStorageFixture(t)
	store, service, _ := seedRequestService(t)
	editResumeFixture(t, store, "INSERT INTO identity_metadata VALUES ('sender','user','true')")
	in := inboxRequest("history-typed")
	in.DeliveryPolicy = &core.RequestDeliveryPolicy{Kind: core.DigestKindFyi, Mode: core.RequestDeliveryPassthrough, Automatic: true}
	if _, err := service.Enqueue(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	editResumeFixture(t, store, "INSERT INTO request_passthrough(request_id,delivered_at_ms,state) VALUES(?,10000,'pending')", in.RequestID)

	check := func(now uint64, state core.RequestHistoryPassthroughState) *core.RequestHistoryPassthrough {
		t.Helper()
		detail := readRequestDetail(t, store, in.RequestID, now)
		if detail == nil || detail.Passthrough == nil || detail.Passthrough.State != state ||
			detail.Final.Status != core.FinalNotRequired || detail.Passthrough.DeliveredAtMs != 10_000 {
			t.Fatalf("%d, state %s: %+v", now, state, detail)
		}
		return detail.Passthrough
	}
	check(10_000+core.DeliveryBindWindowMs, core.RequestHistoryPassthroughPending)
	check(10_001+core.DeliveryBindWindowMs, core.RequestHistoryPassthroughNoAnswer)
	editResumeFixture(t, store, `UPDATE request_passthrough SET state='bound',bound_session='pi-one',bound_at_ms=12000,folded=1
		WHERE request_id=?`, in.RequestID)
	bound := check(12_000+core.DeliveryTurnWindowMs, core.RequestHistoryPassthroughBound)
	if !bound.Folded || bound.BoundAtMs == nil || *bound.BoundAtMs != 12_000 {
		t.Fatalf("exact bound evidence: %+v", bound)
	}
	check(12_001+core.DeliveryTurnWindowMs, core.RequestHistoryPassthroughNoAnswer)
	editResumeFixture(t, store, `INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,
		runtime_pid,runtime_start,created_ms) VALUES('input-batch','receiver','binding','pi','pi-one',12,'start',12000)`)
	editResumeFixture(t, store, `INSERT INTO capture_entries(identity_id,batch_id,kind,request_id,created_ms)
		VALUES ('receiver','input-batch','input',?,12000)`, in.RequestID)
	editResumeFixture(t, store, `UPDATE request_passthrough SET state='answered',answer_text='turn answer',
		answer_provider='pi',answer_truncated=1,answer_ended_ms=13000,settled_at_ms=13000,answer_response=42
		WHERE request_id=?`, in.RequestID)
	answered := check(13_000, core.RequestHistoryPassthroughAnswered)
	if answered.Answer == nil || answered.Answer.Text != "turn answer" || answered.Answer.Provider != "pi" ||
		!answered.Answer.Truncated || answered.Answer.EndedMs != 13_000 ||
		answered.Answer.ResponseSequence == nil || *answered.Answer.ResponseSequence != 42 ||
		answered.InputBatchID == nil || *answered.InputBatchID != "input-batch" ||
		answered.SettledAtMs == nil || *answered.SettledAtMs != 13_000 {
		t.Fatalf("exact passthrough answer: %+v", answered)
	}
}

// Native history detail keeps a pane route distinct from an inbox and
// preserves submitted metadata when the final body is already absent.
func TestRequestHistoryDetailKeepsMissingFinalMetadata(t *testing.T) {
	parallelStorageFixture(t)
	store, service, _ := seedRequestService(t)
	in := paneRequest("history-pane")
	in.Recipient = nil
	if _, err := service.Prepare(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	editResumeFixture(t, store, `UPDATE request_attempts SET response_submitted_at_ms=11000
		WHERE request_id=?`, in.RequestID)
	detail := readRequestDetail(t, store, in.RequestID, 12_000)
	if detail == nil || detail.Attempt.Route.Kind != core.RequestRoutePane || detail.RecipientAcknowledged ||
		detail.Final.Status != core.FinalUnavailable || detail.Final.SubmittedAtMs == nil ||
		*detail.Final.SubmittedAtMs != 11_000 || detail.Final.Response != nil || detail.Final.BodyBytes != nil {
		t.Fatalf("pane detail with unavailable final: %+v", detail)
	}
}

// Native requests/history.rs bounds the BLOB read, preserving NUL and
// discarding only a partial UTF-8 scalar at the byte cap.
func TestRecipientHistoryPreviewRetainsWholeScalarsAndEmbeddedNUL(t *testing.T) {
	text := strings.Repeat("🐈", 159) + "\x00" + "🐈"
	if got, err := requestHistoryPreview([]byte(text)[:historyPreviewBytes]); err != nil || got != strings.Repeat("🐈", 159)+"\x00" {
		t.Fatalf("preview at byte cap = %q, %v", got, err)
	}
	if _, err := requestHistoryPreview([]byte{0xf0, 0x9f}); err == nil {
		t.Fatal("accepted malformed UTF-8 before the byte cap")
	}
}

func TestRecipientHistoryPinsRoomPagingAndRetainedReplyCount(t *testing.T) {
	parallelStorageFixture(t)
	store, service, _ := seedRequestService(t)
	const recipient core.IdentityID = "22222222-2222-4222-8222-222222222222"
	const room core.RoomID = "33333333-3333-4333-8333-333333333333"
	editResumeFixture(t, store, `INSERT INTO identities(id,name,canonical_name,lifetime,created_at,updated_at)
		VALUES(?, 'member', 'member', 'saved', '1', '1')`, recipient)
	ids := []core.RequestID{"req_11111111-1111-4111-8111-111111111111", "req_11111111-1111-4111-8111-111111111112", "req_11111111-1111-4111-8111-111111111113"}
	for _, id := range ids {
		in := inboxRequest(id)
		in.Route.Recipient, in.Recipient = new(recipient), new(recipient)
		if _, err := service.Enqueue(t.Context(), in); err != nil {
			t.Fatal(err)
		}
	}
	editResumeFixture(t, store, "UPDATE request_attempts SET room_id=? WHERE request_id IN (?,?)", room, ids[0], ids[1])
	editResumeFixture(t, store, "UPDATE request_attempts SET thread_root_request_id=? WHERE request_id IN (?,?)", ids[1], ids[0], ids[2])
	editResumeFixture(t, store, "UPDATE request_attempts SET message_expires_at_ms=10000 WHERE request_id=?", ids[0])
	editResumeFixture(t, store, "UPDATE request_recipient_attention_identities SET acknowledged_through=latest_revision WHERE identity_id=?", recipient)
	before := noticeChanges(t, store)
	query := RequestHistoryQuery{RecipientID: new(recipient), RoomID: new(room), Limit: 1}
	page, err := store.ReadRequestHistoryPage(t.Context(), query, 10_000)
	if err != nil || len(page.Items) != 1 || page.NextBefore == nil {
		t.Fatalf("first page = %+v, %v", page, err)
	}
	first := page.Items[0]
	if page.NextBefore.RequestID != ids[1] || page.NextBefore.AtMs != 10_000 ||
		first.Summary.Attempt.RequestID != ids[1] || !first.Summary.RecipientAcknowledged || first.ReplyCount != 2 ||
		first.Preview == nil || *first.Preview != inboxRequest(ids[1]).Message {
		t.Fatalf("first page row = %+v, cursor = %+v", first, page.NextBefore)
	}
	query.Before = page.NextBefore
	page, err = store.ReadRequestHistoryPage(t.Context(), query, 10_000)
	requireNoNoticeWrites(t, store, before)
	if err != nil || len(page.Items) != 1 || page.Items[0].Summary.Attempt.RequestID != ids[0] ||
		page.Items[0].Preview != nil || page.NextBefore != nil {
		t.Fatalf("second page = %+v, %v", page, err)
	}
}

// Native room_change_counts keeps pagination and change-position evidence in one snapshot.
func TestRoomHistoryChangePositionCountsRetainedRows(t *testing.T) {
	parallelStorageFixture(t)
	store, service, _ := seedRequestService(t)
	const room core.RoomID = "44444444-4444-4444-8444-444444444444"
	editResumeFixture(t, store, "UPDATE room_change_floor SET value=(SELECT value FROM change_cursor WHERE id=1) WHERE id=1")
	query := RequestHistoryQuery{RoomID: new(room), Limit: 20}
	open, err := store.ReadRequestHistoryPage(t.Context(), query, 10_000)
	if err != nil || open.Room == nil || open.Room.ChangedSince != nil || len(open.Items) != 0 {
		t.Fatalf("opening page = %+v, %v", open, err)
	}
	in := inboxRequest("room-history")
	if _, err := service.Enqueue(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	editResumeFixture(t, store, "UPDATE request_attempts SET room_id=? WHERE request_id=?", room, in.RequestID)
	// Stamp the update after the opening position like the native request mutation.
	editResumeFixture(t, store, "UPDATE request_attempts SET message_text=message_text||'x',message_bytes=message_bytes+1 WHERE request_id=?", in.RequestID)
	before := noticeChanges(t, store)
	query.Since = &RoomHistorySince{Position: &open.Room.Position}
	page, err := store.ReadRequestHistoryPage(t.Context(), query, 10_000)
	if err != nil || page.Room == nil || page.Room.Position <= open.Room.Position ||
		page.Room.ChangedSince == nil || page.Room.ChangedSince.Count != 1 ||
		page.Room.ChangedSince.More || len(page.Items) != 1 {
		t.Fatalf("changed page = %+v, %+v, %v", page, page.Room, err)
	}
	query.Since.Position = &page.Room.Position
	unchanged, err := store.ReadRequestHistoryPage(t.Context(), query, 10_000)
	if err != nil || unchanged.Room == nil || unchanged.Room.ChangedSince == nil || unchanged.Room.ChangedSince.Count != 0 {
		t.Fatalf("unchanged page = %+v, %+v, %v", unchanged, unchanged.Room, err)
	}
	for _, since := range []*uint64{nil, new(page.Room.Position + 1), new(uint64(0))} {
		query.Since.Position = since
		unknown, err := store.ReadRequestHistoryPage(t.Context(), query, 10_000)
		if err != nil || unknown.Room == nil || unknown.Room.ChangedSince != nil {
			t.Fatalf("unknown position %v = %+v, %+v, %v", since, unknown, unknown.Room, err)
		}
	}
	requireNoNoticeWrites(t, store, before)
}

func TestRequestAnswersMergesFinalsAndCapturedTurns(t *testing.T) {
	parallelStorageFixture(t)
	store, service, _ := seedRequestService(t)
	const originator core.IdentityID = "22222222-2222-4222-8222-222222222222"
	editResumeFixture(t, store, `INSERT INTO identities(id,name,canonical_name,lifetime,created_at,updated_at)
		VALUES(?, 'member', 'member', 'saved', '1', '1')`, originator)
	final := inboxRequest("final")
	final.Originator.IdentityID = new(originator)
	prepared, err := service.Enqueue(t.Context(), final)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.SubmitResponse(t.Context(), core.SubmitResponse{
		RequestID: final.RequestID, Receipt: prepared.Receipt, Body: "retained final",
	}); err != nil {
		t.Fatal(err)
	}
	turn := inboxRequest("turn")
	turn.Originator.IdentityID = new(originator)
	if _, err := service.Enqueue(t.Context(), turn); err != nil {
		t.Fatal(err)
	}
	editResumeFixture(t, store, `INSERT INTO request_passthrough(request_id,state,delivered_at_ms,bound_session,bound_at_ms,settled_at_ms,
		answer_text,answer_provider,answer_truncated,answer_ended_ms,answer_response)
		VALUES ('turn','answered',10000,'session',10000,11000,'captured text','pi',0,10500,42)`)
	before := noticeChanges(t, store)
	page, err := store.ReadRequestAnswers(t.Context(), originator, nil, 1, 11_000)
	if err != nil || len(page.Items) != 1 || page.NextBefore == nil {
		t.Fatalf("first answers page = %+v, %v", page, err)
	}
	if item := page.Items[0]; item.RequestID != turn.RequestID || !item.Turn || item.AtMs != 11_000 ||
		item.ResponseSequence == nil || *item.ResponseSequence != 42 || page.NextBefore.RequestID != turn.RequestID {
		t.Fatalf("turn summary = %+v, cursor = %+v", item, page.NextBefore)
	}
	page, err = store.ReadRequestAnswers(t.Context(), originator, page.NextBefore, 1, 11_000)
	if err != nil || len(page.Items) != 1 || page.NextBefore != nil || page.Items[0].RequestID != final.RequestID ||
		page.Items[0].Turn || page.Items[0].ResponseSequence != nil || page.Items[0].AtMs != 10_000 {
		t.Fatalf("final summary page = %+v, %v", page, err)
	}
	requireNoNoticeWrites(t, store, before)
}

func TestConversationHistorySeparatesMembersAndRoomRows(t *testing.T) {
	parallelStorageFixture(t)
	store, service, _ := seedRequestService(t)
	viewer := core.IdentityID("11111111-1111-4111-8111-111111111111")
	member := core.IdentityID("22222222-2222-4222-8222-222222222222")
	editResumeFixture(t, store, `INSERT INTO identities(id,name,canonical_name,lifetime,created_at,updated_at)
		VALUES(?, 'Viewer', 'viewer', 'saved', '1', '1'), (?, 'Member', 'member', 'saved', '1', '1')`, viewer, member)
	query := ConversationHistoryQuery{Viewer: viewer, Member: member, Limit: 1}
	initial, err := store.ReadConversationHistory(t.Context(), query, 10_000)
	if err != nil || len(initial.Items) != 0 || initial.Member != "active" {
		t.Fatalf("opening conversation = %+v, %v", initial, err)
	}
	for _, id := range []core.RequestID{"request", "scoped"} {
		in := inboxRequest(id)
		in.Originator.IdentityID, in.Route.Recipient, in.Recipient = &viewer, &member, &member
		if _, err := service.Enqueue(t.Context(), in); err != nil {
			t.Fatal(err)
		}
	}
	editResumeFixture(t, store, "UPDATE request_attempts SET room_id='room' WHERE request_id='scoped'")
	before := noticeChanges(t, store)
	query.Since = &initial.Position
	changed, err := store.ReadConversationHistory(t.Context(), query, 10_000)
	if err != nil || changed.Member != "active" || len(changed.Items) != 1 ||
		changed.Items[0].Summary.Attempt.RequestID != "request" || changed.NextBefore != nil ||
		changed.Position.Retained != 1 || changed.ChangedSince == nil || changed.ChangedSince.Count != 1 {
		t.Fatalf("changed conversation = %+v, %v", changed, err)
	}
	requireNoNoticeWrites(t, store, before)
}
