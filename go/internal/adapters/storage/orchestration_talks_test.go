package storage

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func enqueueTalkFixture(t *testing.T, service *RequestService, clock *requestClock, serial uint64, from, to core.IdentityID) core.RequestID {
	t.Helper()
	id := core.RequestID(fmt.Sprintf("req_124e89b1-aa16-4b25-b8e3-%012d", serial))
	in := inboxRequest(id)
	in.Originator.IdentityID, in.Recipient, in.Route.Recipient = &from, &to, &to
	in.Wait, in.ExpiresAtMs = false, uint64(clock.ms)+core.RequestMinExpiryMs
	if _, err := service.Enqueue(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestReadTalkFactsKeepsPairWindowAndBoundsHeldEvidence(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	clock := &requestClock{ms: 10_000}
	service := NewRequestService(store, clock)
	alice, bob := bindingOwnerID, bindingOtherID
	first, second := min(alice, bob), max(alice, bob)
	enqueueTalkFixture(t, service, clock, 1, bob, alice)
	clock.ms = 20_000
	enqueueTalkFixture(t, service, clock, 2, bob, alice)
	var held []core.RequestID
	for n := uint64(0); n < 21; n++ {
		clock.ms = 22_000 + int64(n)
		id := enqueueTalkFixture(t, service, clock, 10+n, bob, alice)
		held = append(held, id)
		editResumeFixture(t, store, "INSERT INTO orchestration_talk_holds(request_id,from_id,to_id,held_ms) VALUES (?,?,?,?)",
			id, bob, alice, clock.ms)
	}
	const observed uint64 = 30_000
	editResumeFixture(t, store, "UPDATE request_attempts SET expires_at_ms=? WHERE request_id IN (SELECT request_id FROM orchestration_talk_holds)", observed)
	editResumeFixture(t, store, "UPDATE request_attempts SET expires_at_ms=? WHERE request_id=?", observed+1, held[20])
	clock.ms = 23_000
	enqueueTalkFixture(t, service, clock, 40, bob, alice)
	clock.ms = 25_000
	enqueueTalkFixture(t, service, clock, 41, alice, bob)
	editResumeFixture(t, store, "INSERT INTO orchestration_settings VALUES (1,7,'UTC')")
	editResumeFixture(t, store, "INSERT INTO orchestration_leads(identity_id) VALUES (?)", alice)
	editResumeFixture(t, store, "INSERT INTO orchestration_talk_resumes(first_id,second_id,resumed_ms) VALUES (?,?,15000)", first, second)
	cursor := roomFixtureCursor(t, store)

	member := "  ＡＬＩ "
	q := core.OrchTalkFactsQuery{Mode: core.OrchTalkFactsTalks, ObservedAtMs: observed, MemberQuery: &member}
	page, err := store.ReadTalkFacts(ctx, q)
	if err != nil || page.Policy.Revision != 7 || len(page.Policy.Identities) != 2 ||
		!slices.Equal(page.SelectedIDs, []core.IdentityID{alice}) || len(page.Pairs) != 1 {
		t.Fatalf("talk facts = %+v, %v", page, err)
	}
	pair := page.Pairs[0]
	if pair.FirstID != first || pair.SecondID != second || pair.Count != 2 || pair.WindowStartMs != 15_000 ||
		pair.LastAtMs == nil || *pair.LastAtMs != 25_000 || pair.HeldCount != 21 || len(pair.Held) != 20 || !pair.HasLiveHold {
		t.Fatalf("talk pair = %+v", pair)
	}
	for i, item := range pair.Held {
		if item.RequestID != held[i] || item.FromID != bob || item.ToID != alice || item.ExpiresAtMs != observed {
			t.Fatalf("held row %d = %+v", i, item)
		}
	}
	q.Mode = core.OrchTalkFactsRoutesNow
	page, err = store.ReadTalkFacts(ctx, q)
	if err != nil || len(page.Pairs) != 0 {
		t.Fatalf("route requires both selected members = %+v, %v", page, err)
	}
	q.MemberQuery = nil
	page, err = store.ReadTalkFacts(ctx, q)
	if err != nil || len(page.Pairs) != 1 || page.Pairs[0].Count != 2 || page.Pairs[0].LastAtMs != nil ||
		page.Pairs[0].HeldCount != 0 || len(page.Pairs[0].Held) != 0 {
		t.Fatalf("present route count-only = %+v, %v", page, err)
	}
	q.Mode = core.OrchTalkFactsRoutesAt
	page, err = store.ReadTalkFacts(ctx, q)
	if err != nil || len(page.Pairs) != 0 || len(page.SelectedIDs) != 2 {
		t.Fatalf("historical route policy only = %+v, %v", page, err)
	}
	if after := roomFixtureCursor(t, store); after != cursor {
		t.Fatalf("talk facts changed cursor: %d to %d", cursor, after)
	}
}

func TestReadTalkFactsPreservesNativeMemberOverflowEvidence(t *testing.T) {
	parallelStorageFixture(t)
	store := testStorage(t)
	ctx := t.Context()
	memberID := func(n int) core.IdentityID {
		return core.IdentityID(fmt.Sprintf("517880b2-4526-4064-a0ed-%012d", n))
	}
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		for n := 0; n <= orchSnapshotMemberLimit; n++ {
			name := fmt.Sprintf("Member-%03d", n)
			if err := tx.Identities().Insert(core.Identity{ID: memberID(n), Name: core.Name(name),
				CanonicalName: core.NormalizeName(name), Lifetime: core.LifetimeSaved}, 1000); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	q := core.OrchTalkFactsQuery{Mode: core.OrchTalkFactsTalks, ObservedAtMs: 10_000}
	page, err := store.ReadTalkFacts(ctx, q)
	if err != nil || len(page.Policy.Identities) != 257 || len(page.SelectedIDs) != 257 || len(page.Pairs) != 0 {
		t.Fatalf("over-limit inventory with no talk pairs: %d/%d, pairs=%v, %v",
			len(page.Policy.Identities), len(page.SelectedIDs), page.Pairs, err)
	}
	q.Mode = core.OrchTalkFactsRoutesNow
	missing := "not-present"
	q.MemberQuery = &missing
	page, err = store.ReadTalkFacts(ctx, q)
	if err != nil || len(page.Policy.Identities) != 257 || len(page.SelectedIDs) != 0 || len(page.Pairs) != 0 {
		t.Fatalf("empty routes selection at overflow: %d/%d, %v", len(page.Policy.Identities), len(page.SelectedIDs), err)
	}
	member := "member-000"
	q.MemberQuery = &member
	page, err = store.ReadTalkFacts(ctx, q)
	if err != nil || !slices.Equal(page.SelectedIDs, []core.IdentityID{memberID(0)}) || len(page.Policy.Identities) != 257 {
		t.Fatalf("filtered routes overflow evidence = %v of %d, %v", page.SelectedIDs, len(page.Policy.Identities), err)
	}
	if _, err := core.ResolveOrchEffective(page.Policy, memberID(0), q.ObservedAtMs, nil); !errors.Is(err, core.ErrOrchLimit) {
		t.Fatalf("selected route must evaluate against the full cap: %v", err)
	}
	clock := &requestClock{ms: int64(q.ObservedAtMs)}
	service := NewRequestService(store, clock)
	enqueueTalkFixture(t, service, clock, 1, memberID(0), memberID(1))
	q.Mode = core.OrchTalkFactsTalks
	page, err = store.ReadTalkFacts(ctx, q)
	if err != nil || len(page.Policy.Identities) != 257 || len(page.Pairs) != 1 ||
		page.Pairs[0].FirstID != memberID(0) || page.Pairs[0].SecondID != memberID(1) {
		t.Fatalf("selected talk must retain overflow pair evidence: %+v, %v", page.Pairs, err)
	}
}

func TestTalkResumeMatchesNativeHeldSetAndRollsBack(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	alice, bob := bindingOwnerID, bindingOtherID
	clock := &requestClock{ms: 10_000}
	service := NewRequestService(store, clock)
	hold := func(n uint64, from, to core.IdentityID, expires uint64) core.RequestID {
		t.Helper()
		id := core.RequestID(fmt.Sprintf("req_124e89b1-aa16-4b25-b8e3-%012d", n))
		in := inboxRequest(id)
		in.Originator.IdentityID, in.Recipient, in.Route.Recipient = &from, &to, &to
		in.Wait = false
		if _, err := service.Prepare(ctx, in); err != nil {
			t.Fatal(err)
		}
		editResumeFixture(t, store, "INSERT INTO orchestration_talk_holds VALUES(?,?,?,?)", id, from, to, clock.ms)
		editResumeFixture(t, store, "UPDATE request_attempts SET expires_at_ms=? WHERE request_id=?", expires, id)
		return id
	}
	const now uint64 = 20_000
	expired := hold(1, alice, bob, now)
	live := hold(2, alice, bob, now+100)
	other := hold(3, bob, alice, now+100)
	editResumeFixture(t, store, "UPDATE request_attempts SET message_expires_at_ms=? WHERE request_id=?", now+1000, live)
	editResumeFixture(t, store, "INSERT INTO orchestration_settings VALUES(1,7,'UTC')")
	_, err := store.ReadTalkResumeFence(ctx, alice, bob, &alice)
	requireRequestFailure(t, err, "ORCH_NOT_PERMITTED", 1)
	editResumeFixture(t, store, "INSERT INTO orchestration_leads VALUES(?)", alice)
	fence, err := store.ReadTalkResumeFence(ctx, bob, alice, &alice)
	if err != nil || fence.ConfigurationRevision != 7 || len(fence.Held) != 3 ||
		fence.Held[0].RequestID != expired || fence.Held[0].ExpiresAtMs != now {
		t.Fatalf("fence = %+v, %v", fence, err)
	}
	resume := func(ids ...core.RequestID) ([]core.RequestID, error) {
		return store.resumeTalks(ctx, bob, alice, &alice, ids, func() uint64 { return now })
	}
	before := roomFixtureCursor(t, store)
	_, err = resume(live, other)
	requireRequestFailure(t, err, "ORCH_CONFLICT", 5)
	if cursor := roomFixtureCursor(t, store); cursor != before {
		t.Fatalf("stale held set wrote cursor: %d != %d", cursor, before)
	}
	editResumeFixture(t, store, "UPDATE request_attempts SET status='definitely_failed' WHERE request_id=?", other)
	before = roomFixtureCursor(t, store)
	_, err = resume(other, expired, live)
	requireRequestFailure(t, err, "ORCH_INPUT_INVALID", 1)
	if cursor := roomFixtureCursor(t, store); cursor != before {
		t.Fatalf("failed queue did not roll back: %d != %d", cursor, before)
	}
	editResumeFixture(t, store, "UPDATE request_attempts SET status='prepared' WHERE request_id=?", other)
	released, err := resume(other, expired, live)
	if err != nil || !slices.Equal(released, []core.RequestID{live, other}) {
		t.Fatalf("released = %v, %v", released, err)
	}
	fence, err = store.ReadTalkResumeFence(ctx, alice, bob, nil)
	if err != nil || len(fence.Held) != 1 || fence.Held[0].RequestID != expired {
		t.Fatalf("remaining = %+v, %v", fence, err)
	}
	err = store.transact(ctx, true, func(r records) error {
		var status core.AttemptStatus
		var expiry, attention uint64
		if err := r.one("SELECT status,expires_at_ms,recipient_attention_revision FROM request_attempts WHERE request_id=?", live).
			Scan(&status, &expiry, &attention); err != nil {
			return err
		}
		if status != core.AttemptQueued || expiry != now+1000 || attention == 0 {
			t.Fatalf("queued = %s expiry=%d attention=%d", status, expiry, attention)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	journal, err := store.ReadJournal(ctx, core.OrchJournalQuery{Subject: core.OrchJournalSubject{Kind: core.OrchSubjectRequest, ID: string(live)}, NowMs: now, Limit: 1})
	if err != nil || len(journal.Items) != 1 || journal.Items[0].Reason != "talk_resumed" || journal.Items[0].ActorID == nil ||
		*journal.Items[0].ActorID != alice || journal.Items[0].ConfigurationRevision != 7 {
		t.Fatalf("release journal = %+v, %v", journal, err)
	}
}

// A pair of one member passes the CLI's checks (native resume_preview and
// resume have no a != b check): its preview holds no other pair's requests,
// and the apply fails like native, at the pair window's first_id < second_id
// constraint, writing nothing.
func TestTalkResumeSameMemberPairTouchesOnlyItsOwnHolds(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	alice, bob := bindingOwnerID, bindingOtherID
	clock := &requestClock{ms: 10_000}
	service := NewRequestService(store, clock)
	const now uint64 = 20_000
	id := core.RequestID("req_124e89b1-aa16-4b25-b8e3-000000000009")
	in := inboxRequest(id)
	in.Originator.IdentityID, in.Recipient, in.Route.Recipient = &alice, &bob, &bob
	in.Wait = false
	if _, err := service.Prepare(ctx, in); err != nil {
		t.Fatal(err)
	}
	editResumeFixture(t, store, "INSERT INTO orchestration_talk_holds VALUES(?,?,?,?)", id, alice, bob, clock.ms)
	editResumeFixture(t, store, "UPDATE request_attempts SET expires_at_ms=? WHERE request_id=?", now+100, id)
	fence, err := store.ReadTalkResumeFence(ctx, alice, alice, nil)
	if err != nil || len(fence.Held) != 0 {
		t.Fatalf("same-member fence = %+v, %v", fence, err)
	}
	before := roomFixtureCursor(t, store)
	released, err := store.resumeTalks(ctx, alice, alice, nil, nil, func() uint64 { return now })
	if err == nil || !strings.Contains(err.Error(), "first_id < second_id") || len(released) != 0 {
		t.Fatalf("same-member resume = %v, %v", released, err)
	}
	if cursor := roomFixtureCursor(t, store); cursor != before {
		t.Fatalf("same-member resume wrote another pair: %d != %d", cursor, before)
	}
	fence, err = store.ReadTalkResumeFence(ctx, alice, bob, nil)
	if err != nil || len(fence.Held) != 1 || fence.Held[0].RequestID != id {
		t.Fatalf("other pair after same-member resume = %+v, %v", fence, err)
	}
}
