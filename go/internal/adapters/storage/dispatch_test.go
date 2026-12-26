package storage

import (
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const roomDispatchOperation core.DispatchOperationID = "b93903f5-4c38-4e1b-81ea-2bc7cfe40fdc"
const otherDispatchOperation core.DispatchOperationID = "6e6bccf7-e661-4390-bc3a-cd9bcb3b7511"

func roomDispatchFixture(t *testing.T) (*Storage, *RequestService, core.RoomDispatchInput) {
	t.Helper()
	store := bindingFixture(t)
	sender := bindingOwnerID
	input := core.RoomDispatchInput{
		OperationID: roomDispatchOperation, RoomID: testRoomID, Kind: core.RequestKindRequest, RetentionDays: 7,
		RecipientIDs: []core.IdentityID{bindingOtherID, bindingOwnerID, bindingOtherID},
		Message:      "  exact 🦀\r\n room text\x00  ",
		Originator:   core.Originator{Kind: core.OriginatorExplicit, IdentityID: &sender},
	}
	room := putRoomFixture(t, store, testRoomID, core.RoomWrite{Name: "Dispatch room", MemberIDs: input.RecipientIDs})
	input.Revision = room.Revision
	return store, NewRequestService(store, &requestClock{ms: 10_000}), input
}

type dispatchReplayClock struct{}

func (dispatchReplayClock) NowMs() int64 { panic("dispatch replay read the clock") }

func assertDispatchRows(t *testing.T, store *Storage, operations, attempts int) {
	t.Helper()
	var actualOperations, actualAttempts int
	err := store.db.QueryRowContext(t.Context(), `SELECT
		(SELECT COUNT(*) FROM office_dispatch_operations), (SELECT COUNT(*) FROM request_attempts)`).
		Scan(&actualOperations, &actualAttempts)
	if err != nil || actualOperations != operations || actualAttempts != attempts {
		t.Fatalf("dispatch rows = (%d, %d), want (%d, %d), %v", actualOperations, actualAttempts, operations, attempts, err)
	}
}

func TestDirectDispatchRecoversReceiptWithoutReplayWake(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	service := NewRequestService(store, &requestClock{ms: 10_000})
	input := core.DirectDispatchInput{
		OperationID: roomDispatchOperation, OriginatorID: bindingOwnerID,
		RecipientID: bindingOtherID, Message: "  exact 🦀\r\n text\x00  ", RetentionDays: 7,
	}
	missing, err := service.ReadDispatchReceipt(ctx, input.OperationID)
	if err != nil || missing != nil {
		t.Fatalf("missing receipt = %+v, %v", missing, err)
	}
	beforeDispatch := roomFixtureCursor(t, store)
	fresh, err := service.DispatchDirect(ctx, input)
	if err != nil || !fresh.Created || !fresh.Receipt.Valid() || len(fresh.Receipt.Items) != 1 ||
		fresh.Wake == nil || *fresh.Wake != (core.DirectDispatchWake{SenderName: "Alice", Message: input.Message}) {
		t.Fatalf("fresh dispatch = %+v, %v", fresh, err)
	}
	// The queued path commits nine changes and the message's place in the
	// timeline before the host wake claim and settlement.
	if delta := roomFixtureCursor(t, store) - beforeDispatch; delta != 10 {
		t.Fatalf("fresh dispatch advanced cursor by %d, want 10", delta)
	}
	item := fresh.Receipt.Items[0]
	if item.RecipientID != input.RecipientID || item.Acceptance != core.DispatchQueued {
		t.Fatalf("fresh receipt item = %+v", item)
	}
	detail, err := service.ShowX(ctx, input.RecipientID, core.XIncoming, item.RequestID)
	if err != nil || detail.Prompt == nil || *detail.Prompt != input.Message || detail.Exchange.RoomID != nil {
		t.Fatalf("direct inbox request = %+v, %v", detail, err)
	}

	withoutClock := NewRequestService(store, dispatchReplayClock{})
	cursor := roomFixtureCursor(t, store)
	lookup, err := withoutClock.ReadDispatchReceipt(ctx, input.OperationID)
	if err != nil || lookup == nil || !reflect.DeepEqual(*lookup, fresh.Receipt) {
		t.Fatalf("lookup = %+v, %v", lookup, err)
	}
	input.RetentionDays = 1
	replayed, err := withoutClock.DispatchDirect(ctx, input)
	if err != nil || replayed.Created || replayed.Wake != nil || !reflect.DeepEqual(replayed.Receipt, fresh.Receipt) {
		t.Fatalf("replay = %+v, %v", replayed, err)
	}
	input.Message += "different"
	_, err = withoutClock.DispatchDirect(ctx, input)
	requireRequestFailure(t, err, "DISPATCH_IDEMPOTENCY_CONFLICT", 1)
	assertDispatchRows(t, store, 1, 1)
	if got := roomFixtureCursor(t, store); got != cursor {
		t.Fatalf("lookup, replay or conflict advanced cursor: %d to %d", cursor, got)
	}

	editResumeFixture(t, store, "UPDATE identities SET retired_at_ms=11000 WHERE id=?", bindingOtherID)
	input.OperationID = otherDispatchOperation
	unavailable, err := service.DispatchDirect(ctx, input)
	if err != nil || !unavailable.Created || unavailable.Wake != nil ||
		len(unavailable.Receipt.Items) != 1 || unavailable.Receipt.Items[0].Acceptance != core.DispatchUnavailable {
		t.Fatalf("dispatch to retired recipient = %+v, %v", unavailable, err)
	}
	assertDispatchRows(t, store, 2, 2)

	// Native receipt lookup and replay still work after attempt retention.
	editResumeFixture(t, store, "DELETE FROM request_attempts WHERE request_id=?", item.RequestID)
	input.OperationID = roomDispatchOperation
	input.Message = *detail.Prompt
	lookup, err = withoutClock.ReadDispatchReceipt(ctx, input.OperationID)
	if err != nil || lookup == nil || !reflect.DeepEqual(*lookup, fresh.Receipt) {
		t.Fatalf("retained lookup = %+v, %v", lookup, err)
	}
	replayed, err = withoutClock.DispatchDirect(ctx, input)
	if err != nil || replayed.Created || replayed.Wake != nil || !reflect.DeepEqual(replayed.Receipt, fresh.Receipt) {
		t.Fatalf("retained replay = %+v, %v", replayed, err)
	}
	assertDispatchRows(t, store, 2, 1)
}

func TestDirectDispatchRequiresExactActiveSavedOriginator(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	service := NewRequestService(store, &requestClock{ms: 10_000})
	input := core.DirectDispatchInput{
		OperationID: roomDispatchOperation, OriginatorID: bindingOwnerID,
		RecipientID: bindingOtherID, Message: "work", RetentionDays: 7,
	}
	first, err := service.DispatchDirect(ctx, input)
	if err != nil || !first.Created {
		t.Fatalf("initial dispatch = %+v, %v", first, err)
	}
	editResumeFixture(t, store, "UPDATE identities SET retired_at_ms=11000 WHERE id=?", bindingOwnerID)
	replacement := core.IdentityID("71f0da70-d145-40b3-90c7-44ab8c2d5942")
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		return tx.Identities().Insert(core.Identity{
			ID: replacement, Name: core.Name(bindingOwnerID), CanonicalName: string(bindingOwnerID), Lifetime: core.LifetimeSaved,
		}, 12_000)
	})
	withoutClock := NewRequestService(store, dispatchReplayClock{})
	cursor := roomFixtureCursor(t, store)
	_, err = withoutClock.DispatchDirect(ctx, input)
	requireRequestFailure(t, err, "NAME_NOT_FOUND", 3)
	input.OperationID = otherDispatchOperation
	_, err = withoutClock.DispatchDirect(ctx, input)
	requireRequestFailure(t, err, "NAME_NOT_FOUND", 3)
	input.OriginatorID = bindingOtherID
	_, err = withoutClock.DispatchDirect(ctx, input)
	requireRequestFailure(t, err, "MCP_SAVED_IDENTITY_REQUIRED", 1)
	assertDispatchRows(t, store, 1, 1)
	if got := roomFixtureCursor(t, store); got != cursor {
		t.Fatalf("refused sender advanced cursor: %d to %d", cursor, got)
	}
}

func TestRoomDispatchDigestMatchesCurrentNativeBytes(t *testing.T) {
	sender := core.IdentityID("71f0da70-d145-40b3-90c7-44ab8c2d5942")
	const recipient core.IdentityID = "804aba9c-6c6b-4b31-a32b-e85fa0431445"
	// Native storage::dispatch_request and the resulting office ledger,
	// generated from main's adapter for exactly these inputs.
	for _, tc := range []struct {
		kind core.RequestKind
		op   core.DispatchOperationID
		want string
	}{
		{core.RequestKindRequest, "22222222-2222-4222-8222-222222222222", "f4cbf01c784a8956e0ad22259d8f53f8a09ecece945d5d0fae03ed840123c12a"},
		{core.RequestKindAnnouncement, "33333333-3333-4333-8333-333333333333", "06149987c27f13d1dbbeaaaae90277ea5286da7244888c122491da06efa5e7f1"},
	} {
		in, ok := (core.RoomDispatchInput{
			OperationID: tc.op, RoomID: testRoomID, Revision: 1, RecipientIDs: []core.IdentityID{recipient, recipient},
			Kind: tc.kind, Message: " <&> \u2028日本\x00\r\n ", RetentionDays: 7,
			Originator: core.Originator{Kind: core.OriginatorExplicit, IdentityID: &sender},
		}).Normalize()
		if !ok {
			t.Fatal("native input did not normalize")
		}
		if got, err := roomDispatchDigest(in); err != nil || got != tc.want {
			t.Fatalf("digest for %s = %s, %v, want %s", tc.kind, got, err, tc.want)
		}
	}
}

func TestRoomDispatchFreezesAudienceAndConflictsNeverWrite(t *testing.T) {
	parallelStorageFixture(t)
	store, service, input := roomDispatchFixture(t)
	ctx := t.Context()
	receipt, err := service.DispatchRoom(ctx, input)
	if err != nil || !receipt.Valid() || receipt.CreatedAtMs != 10_000 || len(receipt.Items) != 2 {
		t.Fatalf("dispatch receipt = %+v, %v", receipt, err)
	}
	for _, item := range receipt.Items {
		if item.Acceptance != core.DispatchQueued {
			t.Fatalf("acceptance = %+v", item)
		}
		detail, err := service.ShowX(ctx, item.RecipientID, core.XIncoming, item.RequestID)
		if err != nil || detail.Prompt == nil || *detail.Prompt != input.Message || detail.Receipt == nil ||
			detail.Exchange.RoomID == nil || *detail.Exchange.RoomID != input.RoomID {
			t.Fatalf("incoming dispatch = %+v, %v", detail, err)
		}
		var origin, provenance string
		if err := store.db.QueryRowContext(ctx, "SELECT origin,originator_kind FROM request_attempts WHERE request_id=?", item.RequestID).
			Scan(&origin, &provenance); err != nil || origin != "person" || provenance != "explicit" {
			t.Fatalf("dispatch origin = %q/%q, %v", origin, provenance, err)
		}
	}
	before := roomFixtureCursor(t, store)
	noClock := NewRequestService(store, dispatchReplayClock{})
	for _, change := range []func(*core.RoomDispatchInput){
		func(in *core.RoomDispatchInput) { in.Message += "\n" },
		func(in *core.RoomDispatchInput) { in.RecipientIDs = []core.IdentityID{bindingOtherID} },
		func(in *core.RoomDispatchInput) { in.Originator.Kind = core.OriginatorVerified },
		func(in *core.RoomDispatchInput) { in.Kind = core.RequestKindAnnouncement },
		func(in *core.RoomDispatchInput) { in.Revision++ },
	} {
		conflict := input
		change(&conflict)
		_, err := noClock.DispatchRoom(ctx, conflict)
		requireRequestFailure(t, err, "DISPATCH_IDEMPOTENCY_CONFLICT", 1)
		assertDispatchRows(t, store, 1, 2)
		if cursor := roomFixtureCursor(t, store); cursor != before {
			t.Fatalf("conflict changed cursor: %d to %d", before, cursor)
		}
	}
	_, err = writeRoomFixture(t, store, func(repo ports.RoomRepo) (core.MeetingRoom, error) {
		return repo.Retire(testRoomID, input.Revision)
	})
	if err != nil {
		t.Fatal(err)
	}
	input.RecipientIDs = []core.IdentityID{bindingOwnerID, bindingOtherID}
	input.RetentionDays = 1
	before = roomFixtureCursor(t, store)
	got, err := noClock.DispatchRoom(ctx, input)
	if err != nil || !reflect.DeepEqual(got, receipt) || roomFixtureCursor(t, store) != before {
		t.Fatalf("replay after retirement = %+v, %v, want %+v", got, err, receipt)
	}
	newIntent := input
	newIntent.OperationID = otherDispatchOperation
	_, err = noClock.DispatchRoom(ctx, newIntent)
	requireRequestFailure(t, err, "ROOM_ROSTER_CHANGED", 1)
	assertDispatchRows(t, store, 1, 2)
}

func TestRoomBroadcastHasNoReplyAndRosterRevisionFencesActiveAudience(t *testing.T) {
	parallelStorageFixture(t)
	store, service, input := roomDispatchFixture(t)
	ctx := t.Context()
	input.Kind = core.RequestKindAnnouncement
	editResumeFixture(t, store, "UPDATE identities SET retired_at_ms=11000 WHERE id=?", bindingOtherID)
	before := roomFixtureCursor(t, store)
	_, err := NewRequestService(store, dispatchReplayClock{}).DispatchRoom(ctx, input)
	requireRequestFailure(t, err, "ROOM_ROSTER_CHANGED", 1)
	if roomFixtureCursor(t, store) != before {
		t.Fatal("roster refusal changed the cursor")
	}
	assertDispatchRows(t, store, 0, 0)
	input.RecipientIDs = []core.IdentityID{bindingOwnerID}
	receipt, err := service.DispatchRoom(ctx, input)
	if err != nil || len(receipt.Items) != 1 {
		t.Fatalf("broadcast = %+v, %v", receipt, err)
	}
	id := receipt.Items[0].RequestID
	detail, err := service.ShowX(ctx, bindingOwnerID, core.XIncoming, id)
	if err != nil || detail.Receipt != nil || detail.Exchange.Kind != core.XAnnouncement ||
		detail.Exchange.Final.Status != core.FinalNotRequired || detail.Exchange.RoomID == nil || *detail.Exchange.RoomID != input.RoomID {
		t.Fatalf("broadcast detail = %+v, %v", detail, err)
	}
	final, err := service.Result(ctx, id)
	if err != nil || final.Status != core.ResponseNotRequired {
		t.Fatalf("broadcast result = %+v, %v", final, err)
	}
}

func TestRoomDispatchReceiptFailureRollsBackAndRetryPublishesOnce(t *testing.T) {
	parallelStorageFixture(t)
	store, service, input := roomDispatchFixture(t)
	ctx := t.Context()
	editResumeFixture(t, store, `CREATE TRIGGER reject_dispatch_receipt BEFORE INSERT ON office_dispatch_operations
		BEGIN SELECT RAISE(ABORT, 'fixture dispatch receipt failure'); END`)
	before := roomFixtureCursor(t, store)
	receipt, err := service.DispatchRoom(ctx, input)
	if err == nil || receipt.OperationID != "" {
		t.Fatalf("failed commit returned receipt = %+v, %v", receipt, err)
	}
	assertDispatchRows(t, store, 0, 0)
	if roomFixtureCursor(t, store) != before {
		t.Fatal("receipt error left request effects")
	}
	editResumeFixture(t, store, "DROP TRIGGER reject_dispatch_receipt")

	db, err := openSQLite(filepath.Join(filepath.Dir(store.path), home.DatabaseName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	other := NewRequestService(&Storage{db: db, path: store.path}, &requestClock{ms: 20_000})
	type result struct {
		receipt core.DispatchReceipt
		err     error
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	for _, candidate := range []*RequestService{service, other} {
		go func() {
			<-start
			got, err := candidate.DispatchRoom(ctx, input)
			results <- result{got, err}
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first.err != nil || second.err != nil || !first.receipt.Valid() || !reflect.DeepEqual(first.receipt, second.receipt) {
		t.Fatalf("concurrent replay = %+v and %+v", first, second)
	}
	assertDispatchRows(t, store, 1, 2)
}

func TestRoomDispatchUsesNativeRouteGrantsAndTalkLimit(t *testing.T) {
	parallelStorageFixture(t)
	store, service, input := roomDispatchFixture(t)
	ctx := t.Context()
	const third core.IdentityID = "44444444-4444-4444-8444-444444444444"
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		return tx.Identities().Insert(core.Identity{ID: third, Name: "Casey", CanonicalName: "casey", Lifetime: core.LifetimeSaved}, 1000)
	})
	input.RecipientIDs = []core.IdentityID{third, bindingOtherID}
	room := putRoomFixture(t, store, testRoomID, core.RoomWrite{
		ExpectedRevision: input.Revision, Name: "Dispatch room", MemberIDs: input.RecipientIDs,
	})
	input.Revision = room.Revision
	editResumeFixture(t, store, "INSERT INTO orchestration_settings VALUES (1,9,'UTC')")
	editResumeFixture(t, store, `INSERT INTO orchestration_plans(id,name,revision,priority,enabled,schedule,fields)
		VALUES (?,'Outbound',1,1,1,'{"kind":"always"}','{"sending":"paused","talkLimit":1}')`, orchPlanID)
	editResumeFixture(t, store, "INSERT INTO orchestration_plan_targets(plan_id,position,target) VALUES (?,0,'{\"kind\":\"all\"}')", orchPlanID)
	editResumeFixture(t, store, "INSERT INTO orchestration_route_grants(from_id,to_id,until_ms) VALUES (?,?,20000)", bindingOwnerID, bindingOtherID)

	dispatch := func(op core.DispatchOperationID, want core.DispatchAcceptance) core.DispatchReceipt {
		t.Helper()
		input.OperationID = op
		result, err := service.DispatchRoom(ctx, input)
		if err != nil || len(result.Items) != 2 {
			t.Fatalf("policy dispatch = %+v, %v", result, err)
		}
		for _, item := range result.Items {
			if item.RecipientID == bindingOtherID && item.Acceptance != want ||
				item.RecipientID == third && item.Acceptance != core.DispatchRestricted {
				t.Fatalf("policy acceptance = %+v, want %s for granted recipient", result, want)
			}
		}
		return result
	}
	dispatch(roomDispatchOperation, core.DispatchQueued)
	held := dispatch(otherDispatchOperation, core.DispatchHeld)
	index := slices.IndexFunc(held.Items, func(i core.DispatchItem) bool { return i.RecipientID == bindingOtherID })
	heldRequest := held.Items[index].RequestID
	assertDispatchRows(t, store, 2, 2)
	var status core.AttemptStatus
	var incoming, expires uint64
	err := store.db.QueryRowContext(ctx, `SELECT status,recipient_attention_revision,expires_at_ms
		FROM request_attempts WHERE request_id=?`, heldRequest).Scan(&status, &incoming, &expires)
	if err != nil || status != core.AttemptPrepared || incoming != 0 || expires != 10_000+orchPersonHoldMs {
		t.Fatalf("held attempt = %v %d %d, %v", status, incoming, expires, err)
	}
	decisions, err := store.ReadJournal(ctx, core.OrchJournalQuery{
		Subject: core.OrchJournalSubject{Kind: core.OrchSubjectRequest, ID: string(heldRequest)}, NowMs: 10000, Limit: 10,
	})
	if err != nil || len(decisions.Items) != 2 || decisions.Items[0].Reason != "route_grant" || decisions.Items[1].Reason != "talk_limit" {
		t.Fatalf("hold journal = %+v, %v", decisions, err)
	}
	block, err := store.ReadJournal(ctx, core.OrchJournalQuery{
		Subject: core.OrchJournalSubject{Kind: core.OrchSubjectIdentity, ID: string(bindingOwnerID)}, NowMs: 10000, Limit: 10,
	})
	if err != nil || len(block.Items) != 1 || block.Items[0].Reason != "route_restricted" {
		t.Fatalf("coalesced route refusal journal = %+v, %v", block, err)
	}
	editResumeFixture(t, store, "UPDATE orchestration_settings SET revision=10 WHERE id=1")
	for range 2 {
		if err := store.transact(ctx, false, func(r records) error { return expireAttempts(r, expires) }); err != nil {
			t.Fatal(err)
		}
	}
	expiry, err := store.ReadJournal(ctx, core.OrchJournalQuery{Subject: core.OrchJournalSubject{Kind: core.OrchSubjectRequest, ID: string(heldRequest)}, NowMs: expires, Limit: 10})
	if err != nil || len(expiry.Items) == 0 {
		t.Fatalf("expiry: %+v %v", expiry, err)
	}
	e := expiry.Items[0]
	if e.Reason != "talk_hold_expired" || e.Outcome != core.OrchOutcomeFailed || e.Action != core.OrchActionDelay || e.ActorID != nil || e.RecipientID == nil || *e.RecipientID != bindingOtherID || e.ConfigurationRevision != 10 || e.TimeZone != "UTC" || len(e.Sources) != 0 {
		t.Fatalf("expiry entry: %+v", e)
	}
	var count int
	err = store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM orchestration_talk_holds JOIN request_attempts USING(request_id)
		JOIN orchestration_decisions ON subject_id=request_id WHERE request_id=? AND status='definitely_failed' AND reason='talk_hold_expired'`, heldRequest).Scan(&count)
	if err != nil || count != 1 {
		t.Fatalf("expired hold and decision count %d: %v", count, err)
	}
}

func TestIncomingRoomAttentionWatermarkUsesExactRetainedScope(t *testing.T) {
	parallelStorageFixture(t)
	store, _, input := roomDispatchFixture(t)
	clock := &requestClock{ms: 10_000}
	service := NewRequestService(store, clock)
	ctx := t.Context()
	room, otherRoom := input.RoomID, secondRoomID
	input.RecipientIDs = []core.IdentityID{bindingOtherID}
	query := core.XQuery{Identity: bindingOtherID, Direction: core.XIncoming, RoomID: &room}
	read := func(query core.XQuery, want core.RequestID) uint64 {
		t.Helper()
		before := roomFixtureCursor(t, store)
		watermark, err := service.IncomingXWatermark(ctx, query.Identity, query.RoomID)
		if err != nil {
			t.Fatal(err)
		}
		page, err := service.ListX(ctx, query)
		if err != nil {
			t.Fatal(err)
		}
		if want == "" {
			if watermark != 0 || len(page.Items) != 0 {
				t.Fatalf("empty scope = %+v, watermark=%d", page, watermark)
			}
		} else if len(page.Items) != 1 || page.Items[0].RequestID != want ||
			page.Items[0].Revision != watermark || page.Items[0].RoomID == nil || *page.Items[0].RoomID != *query.RoomID {
			t.Fatalf("scoped page = %+v, watermark=%d, want %s", page, watermark, want)
		}
		if roomFixtureCursor(t, store) != before {
			t.Fatal("observing incoming attention changed the cursor")
		}
		return watermark
	}
	read(query, "")
	first, err := service.DispatchRoom(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	request := first.Items[0].RequestID
	baseline := read(query, request)
	other := putRoomFixture(t, store, otherRoom, core.RoomWrite{Name: "Unrelated", MemberIDs: input.RecipientIDs})
	input.RoomID, input.Revision, input.OperationID = other.ID, other.Revision, otherDispatchOperation
	otherReceipt, err := service.DispatchRoom(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	otherQuery := query
	otherQuery.RoomID = &otherRoom
	if latest := read(otherQuery, otherReceipt.Items[0].RequestID); latest <= baseline {
		t.Fatalf("unrelated revision %d did not exceed baseline %d", latest, baseline)
	}
	if scoped := read(query, request); scoped != baseline {
		t.Fatalf("other room advanced scoped watermark: %d to %d", baseline, scoped)
	}
	if unscoped, err := service.IncomingXWatermark(ctx, bindingOtherID, nil); err != nil || unscoped <= baseline {
		t.Fatalf("unscoped watermark = %d, %v", unscoped, err)
	}
	_, err = writeRoomFixture(t, store, func(repo ports.RoomRepo) (core.MeetingRoom, error) {
		return repo.Retire(room, 1)
	})
	if err != nil {
		t.Fatal(err)
	}
	read(query, request)
	detail, err := service.ShowX(ctx, bindingOtherID, core.XIncoming, request)
	if err != nil || detail.Receipt == nil {
		t.Fatalf("retained request = %+v, %v", detail, err)
	}
	if _, err := service.SubmitResponse(ctx, core.SubmitResponse{RequestID: request, Receipt: *detail.Receipt, Body: "done"}); err != nil {
		t.Fatal(err)
	}
	replyQuery := core.XQuery{Identity: bindingOwnerID, Direction: core.XIncoming, RoomID: &room}
	read(replyQuery, request)
	if ack, err := service.AckX(ctx, bindingOtherID, core.XIncoming, request, baseline); err != nil || !ack.Changed {
		t.Fatalf("recipient acknowledgement = %+v, %v", ack, err)
	}
	read(query, "")
	read(replyQuery, request)
	editResumeFixture(t, store, "UPDATE request_attempts SET retention_expires_at_ms=20000 WHERE request_id=?", request)
	clock.ms = 20_000
	read(replyQuery, "")
}

func TestRemoteRequestAttribution(t *testing.T) {
	store, service, _ := roomDispatchFixture(t)
	ctx := t.Context()
	input := core.DispatchInput{OperationID: roomDispatchOperation, RecipientIDs: []core.IdentityID{bindingOtherID}, Message: "[remote: Example]\nhello", RemoteDevice: "Phone [A]", Origin: core.RequestOriginPerson, Originator: core.Originator{Kind: core.OriginatorUnknown}, Kind: core.RequestKindRequest, Mode: core.RequestDeliveryRequest}
	receipt, created, err := service.DispatchCreate(ctx, input, 7)
	if err != nil || !created || len(receipt.Items) != 1 {
		t.Fatalf("dispatch = %+v, %v, %v", receipt, created, err)
	}
	id := receipt.Items[0].RequestID
	var message, device string
	var size int
	err = store.db.QueryRowContext(ctx, `SELECT message_text,message_bytes,remote_device FROM request_attempts JOIN request_delivery_policies USING(request_id) WHERE request_id=?`, id).Scan(&message, &size, &device)
	if err != nil || message != input.Message || size != len(input.Message) || device != input.RemoteDevice {
		t.Fatalf("stored %q, %d, %q, %v", message, size, device, err)
	}
	wake, err := service.ReadDispatchInline(ctx, id)
	if err != nil || wake == nil || wake.Message != message || wake.RemoteDevice != device {
		t.Fatalf("inline = %+v, %v", wake, err)
	}
	detail, err := service.ShowX(ctx, bindingOtherID, core.XIncoming, id)
	if err != nil || detail.Prompt == nil || *detail.Prompt != message || detail.RemoteDevice != device {
		t.Fatalf("detail = %+v, %v", detail, err)
	}
	inbox, err := service.Inbox(ctx, core.InboxQuery{Recipient: bindingOtherID})
	if err != nil || len(inbox.Items) != 1 || inbox.Items[0].Preview == nil {
		t.Fatalf("inbox = %+v, %v", inbox, err)
	}
	if got := *inbox.Items[0].Preview; got != message || inbox.Items[0].RemoteDevice != device {
		t.Fatalf("preview = %q", got)
	}
	if _, created, err := service.DispatchCreate(ctx, input, 7); err != nil || created {
		t.Fatalf("replay = %v, %v", created, err)
	}
	input.RemoteDevice = "Other"
	_, _, err = service.DispatchCreate(ctx, input, 7)
	requireRequestFailure(t, err, "DISPATCH_IDEMPOTENCY_CONFLICT", 1)
}
