package storage

import (
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const (
	keptRequestID    core.RequestID  = "req_abcdef00-0000-4000-8000-000000000001"
	keptCaptureID    core.RequestID  = "req_abcdef00-0000-4000-8000-000000000002"
	keptOtherID      core.RequestID  = "req_abcdef00-0000-4000-8000-000000000003"
	keptOutsideOwner core.IdentityID = "87654321-0000-4000-8000-000000000001"
	keptAtMs                         = 10_000
)

func keptReplyFixture(t *testing.T) (*Storage, string) {
	t.Helper()
	store := bindingFixture(t)
	ctx := t.Context()
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		return tx.Identities().Insert(core.Identity{
			ID: keptOutsideOwner, Name: "Other owner", CanonicalName: "other owner", Lifetime: core.LifetimeSaved,
		}, 1000)
	}); err != nil {
		t.Fatal(err)
	}
	service := NewRequestService(store, &requestClock{ms: keptAtMs})
	member := bindingOtherID
	body := strings.Repeat("猫", 160) + "tail\x00"
	for _, fixture := range []struct {
		id       core.RequestID
		owner    core.IdentityID
		sequence uint64
	}{
		{keptRequestID, bindingOwnerID, 1},
		{keptCaptureID, bindingOwnerID, 1},
		{keptOtherID, keptOutsideOwner, 2},
	} {
		in := inboxRequest(fixture.id)
		in.Originator.IdentityID = &fixture.owner
		in.Route.Recipient, in.Recipient = &member, &member
		prepared, err := service.Enqueue(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		if fixture.id == keptRequestID {
			_, err := service.SubmitResponse(ctx, core.SubmitResponse{RequestID: fixture.id, Receipt: prepared.Receipt, Body: body})
			if err != nil {
				t.Fatal(err)
			}
		}
		editResumeFixture(t, store, `UPDATE request_attempts SET keep_reply=1,kept_capture_sequence=?
			WHERE request_id=?`, fixture.sequence, fixture.id)
	}
	editResumeFixture(t, store, `INSERT INTO recent_responses
		(sequence,identity_id,text,ended_ms,provider,truncated,expires_ms,original_bytes,kept_owner_identity_id,ordinary_dropped)
		VALUES (1,?,'shared capture',?,'codex',1,? ,20,?,1),
		       (2,?,'ordinary',?,'codex',0,?,8,NULL,0)`,
		member, keptAtMs, keptAtMs+1, bindingOwnerID, member, keptAtMs, keptAtMs+1)
	return store, body
}

// Native storage/requests/kept.rs::PROJECTION and list_kept_replies.
func TestKeptReplyPagePreservesNativeSourcePrecedenceAndCursor(t *testing.T) {
	parallelStorageFixture(t)
	store, body := keptReplyFixture(t)
	ctx := t.Context()
	before := noticeChanges(t, store)
	page, err := store.ListKeptReplies(ctx, bindingOwnerID, nil, nil, 2)
	want := []core.KeptReplyItem{
		{Key: "rsp_1", MemberID: bindingOtherID, Source: core.KeptReplyTerminal, AtMs: keptAtMs, Excerpt: "shared capture"},
		{Key: string(keptCaptureID), MemberID: bindingOtherID, Source: core.KeptReplyPassthrough, AtMs: keptAtMs, Excerpt: "shared capture"},
	}
	if err != nil || !reflect.DeepEqual(page.Items, want) || !reflect.DeepEqual(page.NextBefore, &core.KeptReplyCursor{AtMs: keptAtMs, Key: string(keptCaptureID)}) {
		t.Fatalf("first page = %+v, %v", page, err)
	}
	member := bindingOtherID
	page, err = store.ListKeptReplies(ctx, bindingOwnerID, &member, page.NextBefore, 2)
	want = []core.KeptReplyItem{
		{Key: string(keptRequestID), MemberID: member, Source: core.KeptReplyRequest, AtMs: keptAtMs, Excerpt: strings.Repeat("猫", 160)},
	}
	if err != nil || !reflect.DeepEqual(page.Items, want) || page.NextBefore != nil {
		t.Fatalf("second page = %+v, %v", page, err)
	}
	empty, err := store.ListKeptReplies(ctx, bindingOwnerID, new(keptOutsideOwner), nil, 64)
	if err != nil || empty.Items == nil || len(empty.Items) != 0 || empty.NextBefore != nil {
		t.Fatalf("other member page = %+v, %v", empty, err)
	}
	for _, want := range []core.KeptReplyDetail{
		{Key: string(keptRequestID), MemberID: member, Source: core.KeptReplyRequest, AtMs: keptAtMs, Text: body},
		{Key: string(keptCaptureID), MemberID: member, Source: core.KeptReplyPassthrough, AtMs: keptAtMs, Text: "shared capture", Truncated: true},
		{Key: "rsp_1", MemberID: member, Source: core.KeptReplyTerminal, AtMs: keptAtMs, Text: "shared capture", Truncated: true},
	} {
		got, err := store.ReadKeptReply(ctx, bindingOwnerID, want.Key)
		if err != nil || got == nil || *got != want {
			t.Fatalf("detail %s = %+v, %v, want %+v", want.Key, got, err, want)
		}
	}
	if got, err := store.ReadKeptReply(ctx, keptOutsideOwner, "rsp_1"); err != nil || got != nil {
		t.Fatalf("wrong-owner read = %+v, %v", got, err)
	}
	for _, key := range []string{"rsp_0", "rsp_01", "rsp_+1", "rsp_9007199254740992", "req_00000000-0000-0000-0000-000000000000"} {
		if _, err := store.ReadKeptReply(ctx, bindingOwnerID, key); !errors.Is(err, errInvalidKeptReply) {
			t.Fatalf("noncanonical detail key %q: %v", key, err)
		}
		if _, err := store.RemoveKeptReply(ctx, bindingOwnerID, key); !errors.Is(err, errInvalidKeptReply) {
			t.Fatalf("noncanonical remove key %q: %v", key, err)
		}
	}
	requireNoNoticeWrites(t, store, before)
}

// Native remove_kept_reply unpins the exact owner/key and cleans an ordinarily
// dropped capture only when neither a terminal nor request pin remains.
func TestRemoveKeptReplyIsOwnerScopedAndRetainsOtherPins(t *testing.T) {
	parallelStorageFixture(t)
	store, body := keptReplyFixture(t)
	ctx := t.Context()
	requireCaptureCount := func(sequence, want int) {
		t.Helper()
		var count int
		err := store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM recent_responses WHERE sequence=?", sequence).Scan(&count)
		if err != nil || count != want {
			t.Fatalf("capture %d count = %d, %v, want %d", sequence, count, err, want)
		}
	}
	remove := func(owner core.IdentityID, key string, want bool) {
		t.Helper()
		if removed, err := store.RemoveKeptReply(ctx, owner, key); err != nil || removed != want {
			t.Fatalf("remove %s for %s = %t, %v, want %t", key, owner, removed, err, want)
		}
	}
	before := noticeChanges(t, store)
	remove(keptOutsideOwner, "rsp_1", false)
	remove(keptOutsideOwner, string(keptCaptureID), false)
	requireNoNoticeWrites(t, store, before)
	remove(bindingOwnerID, "rsp_1", true)
	requireCaptureCount(1, 1)
	remove(bindingOwnerID, string(keptCaptureID), true)
	requireCaptureCount(1, 1)

	editResumeFixture(t, store, `CREATE TEMP TRIGGER refuse_kept_capture_delete BEFORE DELETE ON main.recent_responses
		WHEN OLD.sequence=1 BEGIN SELECT RAISE(ABORT, 'fixture delete refusal'); END`)
	if removed, err := store.RemoveKeptReply(ctx, bindingOwnerID, string(keptRequestID)); err == nil || removed {
		t.Fatalf("failed last-pin cleanup: removed %t, error %v", removed, err)
	}
	if detail, err := store.ReadKeptReply(ctx, bindingOwnerID, string(keptRequestID)); err != nil || detail == nil {
		t.Fatalf("failed last-pin cleanup changed the pin: %v, %v", detail, err)
	}
	requireCaptureCount(1, 1)
	editResumeFixture(t, store, "DROP TRIGGER temp.refuse_kept_capture_delete")

	remove(bindingOwnerID, string(keptRequestID), true)
	requireCaptureCount(1, 0)
	remove(keptOutsideOwner, string(keptOtherID), true)
	requireCaptureCount(2, 1)
	var retained string
	if err := store.db.QueryRowContext(ctx, "SELECT body FROM request_responses WHERE request_id=?", keptRequestID).Scan(&retained); err != nil || retained != body {
		t.Fatalf("ordinary request final changed: %q, %v", retained, err)
	}
	before = noticeChanges(t, store)
	remove(bindingOwnerID, string(keptRequestID), false)
	requireNoNoticeWrites(t, store, before)
}

// Native storage/requests/kept.rs add_kept_reply (#7071): keep an answer already received.
func TestAddKeptReplyKeepsReceivedAnswersUnderTheNativeRules(t *testing.T) {
	parallelStorageFixture(t)
	store, body := keptReplyFixture(t)
	ctx := t.Context()
	add := func(owner core.IdentityID, key string, want core.KeptReplyAddOutcome) *core.KeptReplyItem {
		t.Helper()
		got, err := store.AddKeptReply(ctx, owner, key, keptAtMs)
		if err != nil || got.Outcome != want || (want == core.KeptReplyAdded) != (got.Item != nil) {
			t.Fatalf("add %s for %s = %+v, %v, want %s", key, owner, got, err, want)
		}
		return got.Item
	}
	// Already kept: the existing item comes back unchanged.
	if item := add(bindingOwnerID, string(keptRequestID), core.KeptReplyAdded); item.Source != core.KeptReplyRequest ||
		item.Excerpt != strings.Repeat("猫", 160) {
		t.Fatalf("existing item = %+v", item)
	}
	add(bindingOwnerID, string(keptOtherID), core.KeptReplyAddNotYours)
	add(bindingOwnerID, "req_abcdef00-0000-4000-8000-000000000009", core.KeptReplyAddNotFound)
	add(bindingOwnerID, "rsp_9", core.KeptReplyAddNotFound)

	// A removed request final is kept again.
	if removed, err := store.RemoveKeptReply(ctx, bindingOwnerID, string(keptRequestID)); err != nil || !removed {
		t.Fatalf("remove = %t, %v", removed, err)
	}
	add(bindingOwnerID, string(keptRequestID), core.KeptReplyAdded)
	if detail, err := store.ReadKeptReply(ctx, bindingOwnerID, string(keptRequestID)); err != nil || detail == nil ||
		detail.Text != body {
		t.Fatalf("re-kept detail = %+v, %v", detail, err)
	}

	// A live direct terminal final nobody's request answers is pinned for the person.
	if item := add(bindingOwnerID, "rsp_2", core.KeptReplyAdded); item.Source != core.KeptReplyTerminal {
		t.Fatalf("terminal item = %+v", item)
	}
	var pinned string
	if err := store.db.QueryRowContext(ctx, "SELECT kept_owner_identity_id FROM recent_responses WHERE sequence=2").
		Scan(&pinned); err != nil || pinned != string(bindingOwnerID) {
		t.Fatalf("terminal pin owner = %q, %v", pinned, err)
	}

	// A request of the person's with no answer yet.
	service := NewRequestService(store, &requestClock{ms: keptAtMs})
	unanswered := core.RequestID("req_abcdef00-0000-4000-8000-000000000004")
	in := inboxRequest(unanswered)
	owner, member := bindingOwnerID, bindingOtherID
	in.Originator.IdentityID = &owner
	in.Route.Recipient, in.Recipient = &member, &member
	if _, err := service.Enqueue(ctx, in); err != nil {
		t.Fatal(err)
	}
	add(bindingOwnerID, string(unanswered), core.KeptReplyAddNoAnswer)

	// The 64 budget is shared with every other pin and pending keep.
	if removed, err := store.RemoveKeptReply(ctx, bindingOwnerID, string(keptRequestID)); err != nil || !removed {
		t.Fatalf("remove = %t, %v", removed, err)
	}
	for sequence := 10; sequence < 10+keptReplyBudget; sequence++ {
		editResumeFixture(t, store, `INSERT INTO recent_responses
			(sequence,identity_id,text,ended_ms,provider,truncated,expires_ms,original_bytes,kept_owner_identity_id,ordinary_dropped)
			VALUES (?,?,'pin',?,'codex',0,?,3,?,0)`, sequence, member, keptAtMs, keptAtMs+1, owner)
	}
	add(bindingOwnerID, string(keptRequestID), core.KeptReplyAddFull)

	for _, key := range []string{"rsp_0", "rsp_01", "req_00000000-0000-0000-0000-000000000000"} {
		if _, err := store.AddKeptReply(ctx, bindingOwnerID, key, keptAtMs); !errors.Is(err, errInvalidKeptReply) {
			t.Fatalf("noncanonical add key %q: %v", key, err)
		}
	}
}

func TestKeptSentMessageSurvivesExpiryAndReopen(t *testing.T) {
	parallelStorageFixture(t)
	s, answer := keptReplyFixture(t)
	ctx := t.Context()
	key := "msg_" + string(keptRequestID)
	if got, err := s.AddKeptReply(ctx, keptOutsideOwner, key, keptAtMs); err != nil || got.Outcome != core.KeptReplyAddNotYours {
		t.Fatalf("other owner %+v %v", got, err)
	}
	got, err := s.AddKeptReply(ctx, bindingOwnerID, key, keptAtMs)
	if err != nil || got.Item == nil || got.Item.Source != core.KeptReplySent || got.Item.MemberID != bindingOtherID || got.Item.Key != key || got.Item.AtMs != keptAtMs {
		t.Fatalf("pin %+v %v", got, err)
	}
	editResumeFixture(t, s, "UPDATE request_attempts SET message_text=NULL,message_bytes=NULL WHERE request_id=?", keptRequestID)
	root := home.Root{Dir: filepath.Dir(s.path), Database: s.path}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if detail, err := s.ReadKeptReply(ctx, bindingOwnerID, key); err != nil || detail == nil || detail.Text != inboxRequest(keptRequestID).Message || detail.Truncated {
		t.Fatalf("snapshot %+v %v", detail, err)
	}
	if again, err := s.AddKeptReply(ctx, bindingOwnerID, key, keptAtMs+1); err != nil || !reflect.DeepEqual(again, got) {
		t.Fatalf("repeat %+v %v", again, err)
	}
	member := bindingOtherID
	page, err := s.ListKeptReplies(ctx, bindingOwnerID, &member, nil, 64)
	if err != nil || len(page.Items) != 4 || !slices.Contains(page.Items, *got.Item) {
		t.Fatalf("list %+v %v", page, err)
	}
	if ok, err := s.RemoveKeptReply(ctx, keptOutsideOwner, key); err != nil || ok {
		t.Fatalf("other removal %v %v", ok, err)
	}
	if ok, err := s.RemoveKeptReply(ctx, bindingOwnerID, key); err != nil || !ok {
		t.Fatalf("remove %v %v", ok, err)
	}
	if detail, err := s.ReadKeptReply(ctx, bindingOwnerID, string(keptRequestID)); err != nil || detail == nil || detail.Text != answer {
		t.Fatalf("independent answer %+v %v", detail, err)
	}
	if got, err := s.AddKeptReply(ctx, bindingOwnerID, key, keptAtMs+1); err != nil || got.Outcome != core.KeptReplyAddNotFound {
		t.Fatalf("expired %+v %v", got, err)
	}
}

func TestKeptSentSharesAnswerBudget(t *testing.T) {
	parallelStorageFixture(t)
	s, _ := keptReplyFixture(t)
	ctx := t.Context()
	// The fixture starts with one request answer, a passthrough and a terminal pin.
	editResumeFixture(t, s, `WITH RECURSIVE pins(n) AS (VALUES(10) UNION ALL SELECT n+1 FROM pins WHERE n<69)
 INSERT INTO recent_responses(sequence,identity_id,text,ended_ms,provider,truncated,expires_ms,original_bytes,kept_owner_identity_id,ordinary_dropped)
 SELECT n,?,'pin',?,'codex',0,?,3,?,0 FROM pins`, bindingOtherID, keptAtMs, keptAtMs+1, bindingOwnerID)
	pin := func(request core.RequestID, want core.KeptReplyAddOutcome) {
		t.Helper()
		got, err := s.AddKeptReply(ctx, bindingOwnerID, "msg_"+string(request), keptAtMs)
		if err != nil || got.Outcome != want {
			t.Fatalf("pin %s = %s %v, want %s", request, got.Outcome, err, want)
		}
	}
	pin(keptRequestID, core.KeptReplyAdded)
	pin(keptCaptureID, core.KeptReplyAddFull)
	pin(keptRequestID, core.KeptReplyAdded)
	if ok, err := s.RemoveKeptReply(ctx, bindingOwnerID, "rsp_10"); err != nil || !ok {
		t.Fatalf("unpin %v %v", ok, err)
	}
	pin(keptCaptureID, core.KeptReplyAdded)
	page, err := s.ListKeptReplies(ctx, bindingOwnerID, nil, nil, 64)
	if err != nil || len(page.Items) != 64 || page.NextBefore != nil {
		t.Fatalf("budget = %d %v", len(page.Items), err)
	}
}
