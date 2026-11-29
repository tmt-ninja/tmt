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
	query := RecipientHistoryQuery{RecipientID: recipient, RoomID: new(room), Limit: 1}
	page, err := store.ReadRecipientHistory(t.Context(), query, 10_000)
	if err != nil || len(page.Items) != 1 || page.NextBefore == nil {
		t.Fatalf("first page = %+v, %v", page, err)
	}
	first := page.Items[0]
	if page.NextBefore.RequestID != ids[1] || page.NextBefore.PreparedAtMs != 10_000 ||
		first.Summary.Attempt.RequestID != ids[1] || !first.Summary.RecipientAcknowledged || first.ReplyCount != 2 ||
		first.Preview == nil || *first.Preview != inboxRequest(ids[1]).Message {
		t.Fatalf("first page row = %+v, cursor = %+v", first, page.NextBefore)
	}
	query.Before = page.NextBefore
	page, err = store.ReadRecipientHistory(t.Context(), query, 10_000)
	requireNoNoticeWrites(t, store, before)
	if err != nil || len(page.Items) != 1 || page.Items[0].Summary.Attempt.RequestID != ids[0] ||
		page.Items[0].Preview != nil || page.NextBefore != nil {
		t.Fatalf("second page = %+v, %v", page, err)
	}
}
