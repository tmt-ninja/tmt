package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

type recentWireFixtureItem struct {
	ResponseID    string
	Text          string
	EndedMs       uint64
	Provider      string
	Truncated     bool
	SessionID     *string
	OriginalBytes uint64
}

type recentWireFixturePage struct {
	IdentityID core.IdentityID
	Items      []recentWireFixtureItem
	Coverage   struct {
		OlderDropped     bool
		DroppedThroughMs *uint64
	}
	NowMs uint64
}

func expectRecentWireFixture(t *testing.T, page core.RecentResponsePage, want recentWireFixturePage) {
	t.Helper()
	items := make([]core.RecentResponseItem, 0, len(want.Items))
	for _, row := range want.Items {
		sequence, err := strconv.ParseUint(strings.TrimPrefix(row.ResponseID, "rsp_"), 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		items = append(items, core.RecentResponseItem{Sequence: sequence, Text: row.Text, EndedMs: row.EndedMs,
			Provider: row.Provider, Truncated: row.Truncated, SessionID: row.SessionID, OriginalBytes: row.OriginalBytes})
	}
	if !reflect.DeepEqual(page.Items, items) || page.NextBefore != nil || page.RememberedDriver != nil ||
		!reflect.DeepEqual(page.DroppedThroughMs, want.Coverage.DroppedThroughMs) ||
		(page.DroppedThroughMs != nil) != want.Coverage.OlderDropped {
		t.Fatalf("recent resource = %+v, want items %+v coverage %+v", page, items, want.Coverage)
	}
}

// Native storage/responses.rs::shared_vector_preserves_order_text_and_frozen_expiry.
func TestReadRecentResponsesMatchesNativeSharedVector(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	raw, err := os.ReadFile("../../../../contracts/recent-responses-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var vector struct {
		NowMs                                     uint64
		Captures                                  []recentWireFixtureItem
		Resource, Expiry, UnknownIdentityResource recentWireFixturePage
	}
	if err := json.Unmarshal(raw, &vector); err != nil {
		t.Fatal(err)
	}
	for _, row := range vector.Captures {
		editResumeFixture(t, store, `INSERT INTO recent_responses(identity_id,text,ended_ms,provider,truncated,
			session_id,expires_ms,original_bytes) VALUES(?,?,?,?,0,?,?,?)`, bindingOwnerID, row.Text, row.EndedMs,
			row.Provider, row.SessionID, row.EndedMs+7*24*60*60*1000, len(row.Text))
	}
	before := noticeChanges(t, store)
	dbBefore, walBefore := contextTestBytes(t, store.path), contextTestBytes(t, store.path+"-wal")
	read := func(q core.RecentResponseQuery) core.RecentResponsePage {
		t.Helper()
		page, err := store.ReadRecentResponses(t.Context(), q)
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	q := core.RecentResponseQuery{IdentityID: bindingOwnerID, Limit: 10, NowMs: vector.NowMs}
	expectRecentWireFixture(t, read(q), vector.Resource)
	q.Limit = 1
	for _, sequence := range []uint64{3, 2, 1} {
		page := read(q)
		if len(page.Items) != 1 || page.Items[0].Sequence != sequence ||
			(sequence > 1 && (page.NextBefore == nil || *page.NextBefore != sequence)) ||
			(sequence == 1 && page.NextBefore != nil) {
			t.Fatalf("page before %+v = %+v, expected sequence %d", q.Before, page, sequence)
		}
		q.Before = page.NextBefore
	}
	q.Limit, q.Before, q.NowMs = 10, nil, vector.Expiry.NowMs
	expectRecentWireFixture(t, read(q), vector.Expiry)
	q.IdentityID = vector.UnknownIdentityResource.IdentityID
	expectRecentWireFixture(t, read(q), vector.UnknownIdentityResource)
	requireNoNoticeWrites(t, store, before)
	if !bytes.Equal(dbBefore, contextTestBytes(t, store.path)) || !bytes.Equal(walBefore, contextTestBytes(t, store.path+"-wal")) {
		t.Fatal("recent responses changed Core database bytes")
	}
}

func TestReadRecentResponsesUsesExactCaptureAssociationsAndCoverage(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	const now = 20_000
	editResumeFixture(t, store, `INSERT INTO recent_responses(identity_id,text,ended_ms,provider,truncated,
		expires_ms,original_bytes,ordinary_dropped) VALUES
		(?1,'expired',11000,'claude',0,20000,7,0),
		(?1,'dropped',14000,'claude',0,25000,7,1),
		(?1,'saved prefix',15000,'pi',1,25000,24,0)`, bindingOwnerID)
	editResumeFixture(t, store, `INSERT INTO recent_response_floor(identity_id,dropped_through_ms) VALUES(?,12000)`, bindingOwnerID)
	editResumeFixture(t, store, `INSERT INTO identity_session_preferences(identity_id,remembered_harness,runtime_mode,
		provider_session_id) VALUES(?,'former-driver','default','older-session')`, bindingOwnerID)
	editResumeFixture(t, store, `INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,
		runtime_pid,runtime_start,created_ms) VALUES('fixture-batch',?,?,'pi','fixture-session',120,'start',14000)`, bindingOwnerID, bindingID1)
	editResumeFixture(t, store, `INSERT INTO capture_entries(identity_id,batch_id,kind,response_sequence,created_ms)
		VALUES(?,'fixture-batch','final',3,15000)`, bindingOwnerID)

	service := NewRequestService(store, &requestClock{ms: 10_000})
	for _, row := range []struct {
		id          core.RequestID
		deliveredAt uint64
		expired     bool
	}{
		{"expired-reference", 11_000, true},
		{"z-tied-reference", 12_000, false},
		{"a-exact-reference", 12_000, false},
		{"later-reference", 13_000, false},
	} {
		in := holdRequest()
		in.Wait, in.RequestID, in.AttemptID = false, row.id, core.AttemptID("a_"+string(row.id))
		if _, err := service.Enqueue(ctx, in); err != nil {
			t.Fatal(err)
		}
		if row.expired {
			editResumeFixture(t, store, "UPDATE request_attempts SET retention_expires_at_ms=? WHERE request_id=?", now, row.id)
		}
		editResumeFixture(t, store, `INSERT INTO request_passthrough(request_id,delivered_at_ms,state,bound_session,
			bound_at_ms,answer_text,answer_truncated,answer_provider,answer_ended_ms,settled_at_ms,answer_response)
			VALUES(?,?,'answered','fixture-session',14000,'saved prefix',1,'pi',15000,15000,3)`, row.id, row.deliveredAt)
	}
	before := noticeChanges(t, store)
	q := core.RecentResponseQuery{IdentityID: bindingOwnerID, Limit: 50, NowMs: now}
	page, err := store.ReadRecentResponses(ctx, q)
	if err != nil || len(page.Items) != 1 || page.NextBefore != nil ||
		page.DroppedThroughMs == nil || *page.DroppedThroughMs != 12000 ||
		page.RememberedDriver == nil || *page.RememberedDriver != "former-driver" {
		t.Fatalf("recent page = %+v, %v", page, err)
	}
	item := page.Items[0]
	if item.Sequence != 3 || item.Text != "saved prefix" || item.Provider != "pi" || item.EndedMs != 15000 ||
		!item.Truncated || item.OriginalBytes != 24 || item.SessionID != nil ||
		item.InputBatchID == nil || *item.InputBatchID != "fixture-batch" ||
		item.RequestID == nil || *item.RequestID != "a-exact-reference" {
		t.Fatalf("recent item = %+v", item)
	}
	q.Before = new(uint64(0))
	empty, err := store.ReadRecentResponses(ctx, q)
	if err != nil || empty.Items == nil || len(empty.Items) != 0 || empty.NextBefore != nil ||
		!reflect.DeepEqual(empty.DroppedThroughMs, page.DroppedThroughMs) {
		t.Fatalf("zero cursor page = %+v, %v", empty, err)
	}
	requireNoNoticeWrites(t, store, before)
	editResumeFixture(t, store, "UPDATE identities SET retired_at_ms=? WHERE id=?", now, bindingOwnerID)
	q.Before = nil
	retired, err := store.ReadRecentResponses(ctx, q)
	if err != nil || retired.Items == nil || len(retired.Items) != 0 ||
		!reflect.DeepEqual(retired.DroppedThroughMs, page.DroppedThroughMs) {
		t.Fatalf("retired page = %+v, %v", retired, err)
	}
}

func TestReadRecentResponsesRefusesInvalidBoundsBeforeOpening(t *testing.T) {
	store := &Storage{}
	valid := core.RecentResponseQuery{IdentityID: bindingOwnerID, Limit: 1}
	for _, mutate := range []func(*core.RecentResponseQuery){
		func(q *core.RecentResponseQuery) { q.IdentityID = "04DE7153-8B12-4665-8FBA-718E358FA68C" },
		func(q *core.RecentResponseQuery) { q.IdentityID = "00000000-0000-0000-0000-000000000000" },
		func(q *core.RecentResponseQuery) { q.Limit = 0 },
		func(q *core.RecentResponseQuery) { q.Limit = 51 },
		func(q *core.RecentResponseQuery) { q.NowMs = core.MaxJSSafeInteger + 1 },
		func(q *core.RecentResponseQuery) { q.Before = new(uint64(core.MaxJSSafeInteger + 1)) },
	} {
		q := valid
		mutate(&q)
		if _, err := store.ReadRecentResponses(t.Context(), q); !errors.Is(err, errInvalidRecentResponseQuery) {
			t.Fatalf("recent query %+v = %v", q, err)
		}
	}
}

// rusqlite String decoding rejects malformed UTF-8 in a retained row.
func TestReadRecentResponsesRefusesCorruptTextWithoutWrites(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	editResumeFixture(t, store, `INSERT INTO recent_responses(identity_id,text,ended_ms,provider,
		truncated,expires_ms,original_bytes) VALUES(?,CAST(x'FF' AS TEXT),1000,'pi',0,11000,1)`, bindingOwnerID)
	before := noticeChanges(t, store)
	q := core.RecentResponseQuery{IdentityID: bindingOwnerID, Limit: 1, NowMs: 10000}
	if _, err := store.ReadRecentResponses(t.Context(), q); !errors.Is(err, errRecentResponseText) {
		t.Fatalf("corrupt recent response = %v", err)
	}
	requireNoNoticeWrites(t, store, before)
}
