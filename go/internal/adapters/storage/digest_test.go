package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

const digestTestChecklist core.DigestChecklistID = "0c711d7a-f732-46c2-9fa7-63d5ed0507cc"
const digestTestNext core.DigestChecklistID = "4d0a0945-780a-4c30-9f4d-eebcd17507ca"
const digestTestToken core.DigestAttemptToken = "cf833f67-8323-45d3-9a18-48d48aa48b44"
const digestTestNextToken core.DigestAttemptToken = "b86df686-46b2-42ee-a152-75e261f83316"

func seedDigestRequest(t *testing.T, s *Storage, n uint64, urgent bool) (core.RequestID, core.Receipt) {
	t.Helper()
	from, to := bindingOtherID, bindingOwnerID
	req := inboxRequest(core.RequestID(fmt.Sprintf("req_020b1600-4d94-4f36-91e0-%012d", n)))
	req.Originator.IdentityID, req.Recipient, req.Route.Recipient = &from, &to, &to
	prepared, err := NewRequestService(s, &requestClock{ms: 10000}).Enqueue(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(t.Context(), `INSERT INTO request_delivery_policies(request_id,urgent,kind,automatic,mode)
		VALUES (?,?,'review',1,'request')`, req.RequestID, urgent); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(t.Context(), `INSERT INTO focus_items(identity_id,request_id,kind,source,created_at_ms,
		context_tokens_at_arrival,context_observed_at_ms,phase_at_arrival)
		VALUES (?,?,'review','incoming',10500,0,10200,'working')`, to, req.RequestID); err != nil {
		t.Fatal(err)
	}
	return req.RequestID, prepared.Receipt
}

// Idle delivery starts after the ten-minute notice window so both claim
// opportunities see the same held items.
var digestClaimOpportunities = []struct {
	op  core.DigestOpportunity
	now uint64
}{{core.DigestOpportunityTurnBoundary, 12000}, {core.DigestOpportunityIdle, 612000}}

func TestDigestSkipsAnsweredBeforeLimitAndRechecksAtClaim(t *testing.T) {
	parallelStorageFixture(t)
	for _, tc := range digestClaimOpportunities {
		t.Run(string(tc.op), func(t *testing.T) {
			ctx := t.Context()
			store := bindingFixture(t)
			service := NewRequestService(store, &requestClock{ms: 11000})
			answer := func(id core.RequestID, receipt core.Receipt) {
				t.Helper()
				if _, err := service.SubmitResponse(ctx, core.SubmitResponse{RequestID: id, Receipt: receipt, Body: "Done."}); err != nil {
					t.Fatal(err)
				}
			}
			first, receipt := seedDigestRequest(t, store, 1, false)
			second, next := seedDigestRequest(t, store, 2, false)
			third, _ := seedDigestRequest(t, store, 3, true)
			answer(first, receipt)
			if _, err := service.AckAllX(ctx, bindingOwnerID, core.XIncoming); err != nil {
				t.Fatal(err)
			}
			query := core.DigestClaimableQuery{IdentityID: bindingOwnerID, Opportunity: tc.op, Limit: 2, NowMs: tc.now}
			page, err := store.ClaimableItems(ctx, query)
			if err != nil || page.Total != 2 || len(page.Items) != 2 || page.Items[0].RequestID != second || page.Items[1].RequestID != third {
				t.Fatalf("preview should contain only the two open requests: %+v %v", page, err)
			}
			answer(second, next)
			stats, err := store.ReadStats(ctx, core.DigestIdentityQuery{IdentityIDs: []core.IdentityID{bindingOwnerID}, NowMs: tc.now})
			if err != nil || len(stats) != 1 || stats[0].DueCount != 1 {
				t.Fatalf("due count should exclude answered requests: %+v %v", stats, err)
			}
			claim, err := store.Claim(ctx, core.DigestClaim{IdentityID: bindingOwnerID, Opportunity: query.Opportunity,
				Kind: core.DigestProjectionFull, ChecklistID: digestTestChecklist, AttemptToken: digestTestToken,
				ThroughLimit: &page.Items[1].Sequence, NowMs: tc.now + 1})
			if err != nil || claim == nil {
				t.Fatalf("claim: %+v %v", claim, err)
			}
			got, err := store.ReadChecklist(ctx, core.DigestChecklistQuery{IdentityID: bindingOwnerID, ChecklistID: &claim.ID, Limit: 2, NowMs: tc.now + 2})
			if err != nil || len(got.Items) != 1 || got.Items[0].RequestID != third || got.Items[0].Reply == nil {
				t.Fatalf("sealed checklist lost the open request or included answered work: %+v %v", got, err)
			}
		})
	}
}

func TestDigestSkipsAcknowledgedResultAndAnsweredRequest(t *testing.T) {
	parallelStorageFixture(t)
	for _, tc := range digestClaimOpportunities {
		t.Run(string(tc.op), func(t *testing.T) {
			ctx := t.Context()
			store := holdStorageFixture(t)
			// Use a normal result after policy expiry so it opens a delivery
			// alone until acknowledged.
			tc.now += 30000
			service := NewRequestService(store, &requestClock{ms: 11000})
			in := holdRequest()
			in.Originator.IdentityID, in.Recipient, in.Route.Recipient = in.Recipient, in.Originator.IdentityID, in.Originator.IdentityID
			in.Wait = false
			reply := enqueueQuietReplyFixture(t, service, in)
			if _, _, err := service.SubmitResponseWithHint(ctx, reply, nil); err != nil {
				t.Fatal(err)
			}
			query := core.DigestClaimableQuery{IdentityID: *in.Originator.IdentityID, Opportunity: tc.op, Limit: 1, NowMs: tc.now}
			if page, err := store.ClaimableItems(ctx, query); err != nil || len(page.Items) != 1 || page.Items[0].Source != core.DigestSourceResult {
				t.Fatalf("missing first result: %+v %v", page, err)
			}
			if _, err := service.AckAllX(ctx, query.IdentityID, core.XOutgoing); err != nil {
				t.Fatal(err)
			}
			id, receipt := seedDigestRequest(t, store, 9, false)
			if _, err := service.SubmitResponse(ctx, core.SubmitResponse{RequestID: id, Receipt: receipt, Body: "done"}); err != nil {
				t.Fatal(err)
			}
			for _, identity := range []core.IdentityID{bindingOwnerID, bindingOtherID} {
				query.IdentityID = identity
				if page, err := store.ClaimableItems(ctx, query); err != nil || len(page.Items) != 0 {
					t.Fatalf("obsolete preview for %s: %+v %v", identity, page, err)
				}
				if claim, err := store.Claim(ctx, core.DigestClaim{IdentityID: identity, Opportunity: query.Opportunity,
					Kind: core.DigestProjectionFull, ChecklistID: digestTestChecklist, AttemptToken: digestTestToken,
					NowMs: query.NowMs}); err != nil || claim != nil {
					t.Fatalf("obsolete claim for %s: %+v %v", identity, claim, err)
				}
			}
		})
	}
}

func TestDigestClaimSealsExactPrefixAndSettlesOnce(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	first, receipt := seedDigestRequest(t, store, 1, false)
	second, _ := seedDigestRequest(t, store, 2, true)
	const rootText = "Review the saved sketch.\nDigest root fixture."
	if _, err := store.db.ExecContext(ctx,
		"UPDATE request_attempts SET message_text=?,message_bytes=?,message_expires_at_ms=12200 WHERE request_id=?",
		rootText, len(rootText), second); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx,
		"UPDATE request_attempts SET thread_root_request_id=? WHERE request_id=?", second, first); err != nil {
		t.Fatal(err)
	}
	assertRetainedRoot := func(item core.DigestItem) {
		t.Helper()
		root := item.ThreadRoot
		if root == nil || root.RequestID != second || root.Text == nil || *root.Text != rootText {
			t.Fatalf("retained Digest root = %+v, want %s with the exact retained prompt", root, second)
		}
	}
	if _, err := store.db.ExecContext(ctx, "INSERT INTO identity_metadata VALUES (?,'user','true')", bindingOtherID); err != nil {
		t.Fatal(err)
	}
	policy := core.DigestPolicyWrite{IdentityID: bindingOwnerID, OwnerID: bindingOtherID, SetterID: bindingOtherID, UntilMs: 30000, NowMs: 11000}
	view, err := store.WritePolicy(ctx, policy)
	if err != nil || view.Policy == nil || view.Policy.Revision != 1 || view.HeldCount != 2 {
		t.Fatalf("policy view: %+v %v", view, err)
	}
	if _, err := store.WritePolicy(ctx, policy); err == nil {
		t.Fatal("stale policy revision was accepted")
	} else {
		requireRequestFailure(t, err, "DIGEST_REVISION_CONFLICT", 5)
	}
	views, err := store.ReadPolicies(ctx, core.DigestIdentityQuery{IdentityIDs: []core.IdentityID{bindingOtherID, bindingOwnerID, bindingOtherID}, NowMs: 11100})
	if err != nil || len(views) != 3 || views[0].IdentityID != bindingOtherID || views[1].HeldCount != 2 || views[2].Policy != nil {
		t.Fatalf("caller policy order: %+v %v", views, err)
	}
	stats, err := store.ReadStats(ctx, core.DigestIdentityQuery{IdentityIDs: []core.IdentityID{bindingOwnerID}, NowMs: 11100})
	if err != nil || len(stats) != 1 || stats[0].DueCount != 0 || stats[0].OldestHeldAgeMs == nil || *stats[0].OldestHeldAgeMs != 600 ||
		stats[0].NextEligibleAtMs == nil || *stats[0].NextEligibleAtMs != 30000 {
		t.Fatalf("stats before due: %+v %v", stats, err)
	}

	read := core.DigestChecklistQuery{IdentityID: bindingOwnerID, NowMs: 11200, Limit: 5}
	list, err := store.ReadChecklist(ctx, read)
	if err != nil || list.Total != 2 || len(list.Items) != 2 {
		t.Fatalf("unsealed checklist: %+v %v", list, err)
	}
	item := list.Items[0]
	if item.RequestID != first || item.SenderID == nil || *item.SenderID != bindingOtherID || item.SenderName == nil || !item.FromUser ||
		item.Prompt == nil || *item.Prompt != inboxRequest(first).Message || item.Reply == nil || item.Reply.Receipt != receipt ||
		item.Reply.Route.Kind != core.RequestRouteInbox || item.ContextTokensAtArrival == nil || *item.ContextTokensAtArrival != 0 {
		t.Fatalf("live canonical item: %+v", item)
	}

	claim := core.DigestClaim{IdentityID: bindingOwnerID, ChecklistID: digestTestChecklist, AttemptToken: digestTestToken,
		Opportunity: core.DigestOpportunityIdle, Kind: core.DigestProjectionFull, NowMs: 12000, ThroughLimit: &item.Sequence}
	if got, err := store.Claim(ctx, claim); err != nil || got != nil {
		t.Fatalf("idle claim before due = %+v %v", got, err)
	}
	due, err := store.MarkDue(ctx, core.DigestDueQuery{IdentityID: bindingOwnerID, NowMs: 12000})
	if err != nil || due.HeldCount != 2 || due.ThroughSequence != list.Items[1].Sequence {
		t.Fatalf("due watermark: %+v %v", due, err)
	}
	preview, err := store.ClaimableItems(ctx, core.DigestClaimableQuery{IdentityID: bindingOwnerID, Opportunity: core.DigestOpportunityIdle, Limit: 1, NowMs: 12100})
	if err != nil || len(preview.Items) != 1 || preview.Items[0].RequestID != first {
		t.Fatalf("preview: %+v %v", preview, err)
	}
	assertRetainedRoot(preview.Items[0])

	if _, err := store.db.ExecContext(ctx, `CREATE TRIGGER fail_digest_input BEFORE INSERT ON capture_entries
		BEGIN SELECT RAISE(ABORT,'capture refused'); END`); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Claim(ctx, claim); err == nil || got != nil {
		t.Fatalf("failed capture reservation granted a claim: %+v %v", got, err)
	}
	list, err = store.ReadChecklist(ctx, read)
	if err != nil || list.Total != 2 || list.ActiveChecklist != nil {
		t.Fatalf("claim or membership leaked: %+v %v", list, err)
	}
	if _, err := store.db.ExecContext(ctx, "DROP TRIGGER fail_digest_input"); err != nil {
		t.Fatal(err)
	}

	got, err := store.Claim(ctx, claim)
	if err != nil || got == nil || got.ThroughSequence != item.Sequence || got.State != core.DigestStateClaimed {
		t.Fatalf("prefix claim: %+v %v", got, err)
	}
	read.ChecklistID = &got.ID
	list, err = store.ReadChecklist(ctx, read)
	if err != nil || list.Total != 1 || len(list.Items) != 1 || list.Items[0].RequestID != first {
		t.Fatalf("sealed membership: %+v %v", list, err)
	}
	assertRetainedRoot(list.Items[0])
	expiredRead := read
	expiredRead.NowMs = 12200
	expired, err := store.ReadChecklist(ctx, expiredRead)
	if err != nil || len(expired.Items) != 1 || expired.Items[0].ThreadRoot == nil ||
		expired.Items[0].ThreadRoot.RequestID != second || expired.Items[0].ThreadRoot.Text != nil {
		t.Fatalf("sealed root at prompt expiry: %+v %v", expired, err)
	}
	if repeat, err := store.Claim(ctx, claim); err != nil || repeat != nil {
		t.Fatalf("replay granted transport: %+v %v", repeat, err)
	}
	settle := core.DigestSettlement{IdentityID: bindingOwnerID, ChecklistID: got.ID, AttemptToken: digestTestNextToken, Outcome: core.DigestStateDelivered, NowMs: 12500}
	_, err = store.Settle(ctx, settle)
	requireRequestFailure(t, err, "DIGEST_ATTEMPT_MISMATCH", 5)
	settle.AttemptToken = got.AttemptToken
	if changed, err := store.Settle(ctx, settle); err != nil || !changed {
		t.Fatalf("settle: %t %v", changed, err)
	}
	if changed, err := store.Settle(ctx, settle); err != nil || changed {
		t.Fatalf("settlement replay: %t %v", changed, err)
	}
	assertDisciplineCount(t, store, 1)
	settle.Outcome = core.DigestStateUncertain
	_, err = store.Settle(ctx, settle)
	requireRequestFailure(t, err, "DIGEST_STATE_INVALID", 5)

	history, err := store.ReadHistory(ctx, read)
	if err != nil || len(history.Checklists) != 1 || history.DeliveredDigests != 1 {
		t.Fatalf("history: %+v %v", history, err)
	}
	encodedHistory, err := json.Marshal(history)
	if err != nil || strings.Contains(string(encodedHistory), "Digest root fixture.") {
		t.Fatalf("history exposed the root prompt: %s, %v", encodedHistory, err)
	}
	h := history.Checklists[0]
	if h.Outcome != core.DigestStateDelivered || h.SealedCount == nil || *h.SealedCount != 1 || h.SettledAtMs == nil ||
		*h.SettledAtMs != 12500 || len(h.Items) != 1 || !reflect.DeepEqual(h.Items[0], item.DigestItemEvidence) {
		t.Fatalf("content-free settlement evidence: %+v", h)
	}
	var delivery string
	if err := store.db.QueryRowContext(ctx, "SELECT delivery FROM capture_entries WHERE request_id=?", first).Scan(&delivery); err != nil || delivery != "delivered" {
		t.Fatalf("capture state = %q %v", delivery, err)
	}
	read.ChecklistID = nil
	list, err = store.ReadChecklist(ctx, read)
	if err != nil || list.Total != 1 || list.Items[0].RequestID != second {
		t.Fatalf("unsealed suffix: %+v %v", list, err)
	}
	// A different runtime cannot use the stopped runtime's claimed authority.
	claim.ChecklistID, claim.AttemptToken, claim.ThroughLimit = digestTestNext, digestTestNextToken, nil
	claim.Opportunity = core.DigestOpportunityTurnBoundary
	claim.Launch = &core.DigestLaunchFence{Expected: binding, Driver: core.DriverClaude, ProviderSession: "wrong"}
	_, err = store.Claim(ctx, claim)
	requireRequestFailure(t, err, "DIGEST_ATTEMPT_MISMATCH", 5)
}

func TestDigestStaleMarkerCannotWakeForEarlyLowRequest(t *testing.T) {
	parallelStorageFixture(t)
	store := holdStorageFixture(t)
	request, _ := seedDigestRequest(t, store, 1, false)
	editResumeFixture(t, store, "INSERT INTO digest_priorities VALUES (?,'low','low',60000)", request)
	editResumeFixture(t, store, "INSERT INTO orchestration_pending_wakes(identity_id,released_classes,released_at_ms) VALUES (?,1,11000)", bindingOwnerID)
	ctx := t.Context()
	if wakes, err := store.DigestHeldWakes(ctx, core.DigestDueQuery{IdentityID: bindingOwnerID, NowMs: 21000}); err != nil || wakes {
		t.Fatalf("stale marker woke a low request: %t %v", wakes, err)
	}
	q := core.DigestClaim{IdentityID: bindingOwnerID, ChecklistID: digestTestChecklist, AttemptToken: digestTestToken,
		Opportunity: core.DigestOpportunityIdle, Kind: core.DigestProjectionIncomingSummary, NowMs: 21000}
	if c, err := store.Claim(ctx, q); err != nil || c != nil {
		t.Fatalf("stale summary: %+v %v", c, err)
	}
	if pending, err := store.WakePending(ctx, bindingOwnerID); err != nil || pending {
		t.Fatalf("stale marker retained: %t %v", pending, err)
	}
}

func TestDigestReceivingSummaryFreezeAndWakeAdmission(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	store, _, _ := DisciplineFixture(t, true)
	first, _ := seedDigestRequest(t, store, 1, false)
	seedDigestRequest(t, store, 2, true)
	receiving := core.DigestReceivingWrite{Enabled: true, Default: core.OrchReceiving{Mode: core.OrchReceivingAuto},
		Members: []core.DigestReceivingMember{{IdentityID: bindingOtherID, Receiving: core.OrchReceiving{Mode: core.OrchReceivingDirect}},
			{IdentityID: bindingOwnerID, Receiving: core.OrchReceiving{Mode: core.OrchReceivingAuto}}}}
	if rev, err := store.SyncReceiving(ctx, receiving); err != nil || rev != 1 {
		t.Fatalf("publish: %d %v", rev, err)
	}
	receiving.ExpectedRevision = 1
	receiving.Members[0], receiving.Members[1] = receiving.Members[1], receiving.Members[0]
	if rev, err := store.SyncReceiving(ctx, receiving); err != nil || rev != 1 {
		t.Fatalf("identical settings: %d %v", rev, err)
	}
	receiving.ExpectedRevision = 0
	_, err := store.SyncReceiving(ctx, receiving)
	requireRequestFailure(t, err, "ORCH_CONFLICT", 5)

	if _, err := store.db.ExecContext(ctx, "INSERT INTO orchestration_pending_wakes(identity_id,released_classes,released_at_ms) VALUES (?,3,11000)", bindingOwnerID); err != nil {
		t.Fatal(err)
	}
	q := core.DigestClaim{IdentityID: bindingOwnerID, ChecklistID: digestTestChecklist, AttemptToken: digestTestToken,
		Opportunity: core.DigestOpportunityIdle, Kind: core.DigestProjectionIncomingSummary, NowMs: 12000}
	got, err := store.Claim(ctx, q)
	if err != nil || got == nil || got.Summary == nil || got.Summary.IncomingCount != 2 || got.Summary.UrgentCount != 1 {
		t.Fatalf("summary freeze: %+v %v", got, err)
	}
	if got.Reminder != "" {
		t.Fatal("summary cannot carry a reminder")
	}
	if next, err := store.WakeAdmissionMs(ctx); err != nil || next != 13000 {
		t.Fatalf("admission clock: %d %v", next, err)
	}
	if changed, err := store.SettleStalledIdle(ctx, bindingOwnerID, q.NowMs+staleIdleClaimMs); err != nil || changed {
		t.Fatalf("full idle recovery touched summary: %t %v", changed, err)
	}
	var count int
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM capture_entries WHERE delivery<>'pending' OR checklist_id IS NOT NULL OR batch_id IS NOT NULL").Scan(&count); err != nil || count != 0 {
		t.Fatalf("summary reserved full capture: %d %v", count, err)
	}
	settle := core.DigestSettlement{IdentityID: q.IdentityID, ChecklistID: q.ChecklistID, AttemptToken: q.AttemptToken,
		Outcome: core.DigestStateDefinitelyUnsent, NowMs: 12100}
	if changed, err := store.Settle(ctx, settle); err != nil || !changed {
		t.Fatalf("release summary: %v %v", changed, err)
	}
	assertDisciplineCount(t, store, 0)
	q.ChecklistID, q.AttemptToken, q.NowMs = digestTestNext, digestTestNextToken, 12999
	if got, err := store.Claim(ctx, q); err != nil || got != nil {
		t.Fatalf("global wake clock bypassed: %+v %v", got, err)
	}
	q.NowMs = 13000
	got, err = store.Claim(ctx, q)
	if err != nil || got == nil || got.Summary == nil || got.Summary.IncomingCount != 2 {
		t.Fatalf("reclaimed unsent summary: %+v %v", got, err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE request_delivery_policies SET urgent=1 WHERE request_id=?", first); err != nil {
		t.Fatal(err)
	}
	settle.ChecklistID, settle.AttemptToken, settle.Outcome, settle.NowMs = q.ChecklistID, q.AttemptToken, core.DigestStateUncertain, 13500
	if changed, err := store.Settle(ctx, settle); err != nil || !changed {
		t.Fatalf("settle summary uncertain: %v %v", changed, err)
	}
	assertDisciplineCount(t, store, 2)
	h, err := store.ReadHistory(ctx, core.DigestChecklistQuery{IdentityID: bindingOwnerID, ChecklistID: &q.ChecklistID, NowMs: 14000, Limit: 1})
	if err != nil || len(h.Checklists) != 1 || h.Checklists[0].Summary == nil || h.Checklists[0].Summary.UrgentCount != 1 ||
		h.Checklists[0].RetainedCount != 2 || h.Checklists[0].NextItemAfter == nil || h.DeliveredDigests != 0 {
		t.Fatalf("frozen summary history: %+v %v", h, err)
	}
	if d := h.Checklists[0].Discipline; d == nil || d.Result != "no_space" {
		t.Fatalf("summary history %+v", d)
	}
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM orchestration_pending_wakes").Scan(&count); err != nil || count != 0 {
		t.Fatalf("uncertain summary was reoffered: %d %v", count, err)
	}
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM orchestration_decisions WHERE reason='digest_uncertain'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("frozen receiving decision unavailable: %d %v", count, err)
	}
	// The settled summary still has two retained members as asserted above,
	// but its public checklist page only exposes the frozen counts.
	page, err := store.ReadChecklist(ctx, core.DigestChecklistQuery{
		IdentityID: bindingOwnerID, ChecklistID: &q.ChecklistID, NowMs: 14000, Limit: 1,
	})
	selected := page.SelectedChecklist
	if err != nil || selected == nil || selected.ID != q.ChecklistID || selected.State != core.DigestStateUncertain ||
		selected.Projection != core.DigestProjectionIncomingSummary || selected.Summary == nil ||
		selected.Summary.IncomingCount != 2 || selected.Summary.UrgentCount != 1 ||
		page.ActiveChecklist != nil || page.Total != 2 || page.Items == nil || len(page.Items) != 0 {
		t.Fatalf("settled summary selection = %+v, %v", page, err)
	}
}

func TestDigestCalendarPinsDSTBoundaries(t *testing.T) {
	zone := "America/New_York"
	calendar, err := orchestration.LoadCalendar(&zone)
	if err != nil {
		t.Fatal(err)
	}
	spring := int32(time.Date(2026, 3, 8, 0, 0, 0, 0, time.UTC).Unix() / 86400)
	want := uint64(time.Date(2026, 3, 8, 7, 0, 0, 0, time.UTC).UnixMilli())
	if got, err := calendar.Boundary(spring, 2*60+30, false); err != nil || got != want {
		t.Fatalf("spring gap: %d, %v, want %d", got, err, want)
	}
	fall := int32(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC).Unix() / 86400)
	first, firstErr := calendar.Boundary(fall, 90, false)
	last, lastErr := calendar.Boundary(fall, 90, true)
	if firstErr != nil || lastErr != nil || first != uint64(time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC).UnixMilli()) ||
		last-first != 3600000 {
		t.Fatalf("fall fold: %d to %d, %v / %v", first, last, firstErr, lastErr)
	}
}

func TestDigestReceivingUsesSharedPlanAndFencesCalendar(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	if _, err := store.db.ExecContext(ctx, `INSERT INTO orchestration_settings VALUES (1,42,'America/New_York');
		INSERT INTO orchestration_plans(id,name,revision,priority,enabled,schedule,fields)
		VALUES (?,'Daily hold',3,1,1,'{"kind":"daily","start":"02:30","end":"04:00"}',
			'{"receiving":{"mode":"hold"}}');
		INSERT INTO orchestration_plan_targets(plan_id,position,target) VALUES (?,0,'{"kind":"all"}')`, orchPlanID, orchPlanID); err != nil {
		t.Fatal(err)
	}
	publication := core.DigestReceivingWrite{Enabled: true, Default: core.OrchReceiving{Mode: core.OrchReceivingAuto}}
	if _, err := store.SyncReceiving(ctx, publication); err != nil {
		t.Fatal(err)
	}
	calendar, err := store.loadDigestCalendar(ctx)
	if err != nil {
		t.Fatal(err)
	}
	now := uint64(time.Date(2026, 3, 8, 7, 15, 0, 0, time.UTC).UnixMilli())
	start := uint64(time.Date(2026, 3, 8, 7, 0, 0, 0, time.UTC).UnixMilli())
	end := uint64(time.Date(2026, 3, 8, 8, 0, 0, 0, time.UTC).UnixMilli())
	read := func() (digestReceiving, error) {
		var value digestReceiving
		err := store.transact(ctx, false, func(r records) error {
			identity, err := r.Identities().FindByID(bindingOwnerID)
			if err != nil {
				return err
			}
			value, err = resolveDigestReceiving(r, identity, calendar, now)
			return err
		})
		return value, err
	}
	value, err := read()
	if err != nil || value.mode != core.OrchReceivingHold || value.revision != 42 || value.zone != "America/New_York" ||
		value.source.Kind != core.OrchSourcePlan || value.source.PlanID == nil || *value.source.PlanID != orchPlanID ||
		value.source.Slot == nil || *value.source.Slot != (core.OrchTimeSlot{StartMs: start, EndMs: end}) ||
		value.nextChange == nil || *value.nextChange != end {
		t.Fatalf("scheduled receiving = %+v, %v", value, err)
	}
	publication.Enabled, publication.ExpectedRevision = false, 1
	if _, err := store.SyncReceiving(ctx, publication); err != nil {
		t.Fatal(err)
	}
	value, err = read()
	if err != nil || value.mode != core.OrchReceivingDirect || value.source.Kind != core.OrchSourceBase || value.source.Revision != 2 {
		t.Fatalf("receiving with master switch off = %+v, %v", value, err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE orchestration_settings SET time_zone='UTC' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if value, err := read(); err == nil || !strings.Contains(err.Error(), "calendar selection changed") || value.mode != "" {
		t.Fatalf("stale calendar was used: %+v, %v", value, err)
	}
}

func TestDigestRefusesUnknownStoredEnums(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	seedDigestRequest(t, store, 1, false)
	ctx := t.Context()
	if _, err := store.db.ExecContext(ctx, "PRAGMA ignore_check_constraints=ON"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE focus_items SET phase_at_arrival='unknown-future-value'"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReadChecklist(ctx, core.DigestChecklistQuery{IdentityID: bindingOwnerID, Limit: 1, NowMs: 12000}); !errors.Is(err, errDigestEvidence) {
		t.Fatalf("unknown stored phase = %v", err)
	}
	if !core.DigestStateDelivered.Valid() || core.DigestState(strings.Repeat("z", 2)).Valid() {
		t.Fatal("Digest state enum admission")
	}
}

// The active checklist's read failure is user-facing through talk's flush
// warning: native prints classify's text for it (storage/requests/digest.rs
// :317-323, storage/errors.rs :130-142), never the driver's.
func TestActiveDigestReadFailureCarriesNativeText(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	if _, err := store.db.ExecContext(ctx, "PRAGMA ignore_check_constraints=ON"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO focus_checklists
		(id,identity_id,attempt_token,through_sequence,state,created_at_ms)
		VALUES(?,?,?,1,'claimed',-1)`, digestTestChecklist, bindingOwnerID, digestTestToken); err != nil {
		t.Fatal(err)
	}
	err := store.transact(ctx, false, func(r records) error {
		_, err := activeDigest(r, bindingOwnerID)
		return err
	})
	// The text is native's; the driver's own error stays the cause.
	if err == nil || err.Error() != "Read active digest checklist failed" {
		t.Fatalf("active checklist read = %v", err)
	}
	if cause := errors.Unwrap(err); cause == nil || !strings.Contains(cause.Error(), "created_at_ms") {
		t.Fatalf("active checklist read lost its cause: %v", cause)
	}
}

func TestDigestReadsClassifyFailuresByNativeOperation(t *testing.T) {
	for _, tc := range []struct {
		name, fault, operation, cause string
	}{
		{"exact checklist", "", "Read digest checklist attempt", "created_at_ms"},
		{"stranded claim", "", "Read stranded digest claim", "created_at_ms"},
		{"history watermark", "ALTER TABLE change_cursor RENAME COLUMN value TO fixture_value", "Read checklist history watermark", "value"},
		{"history retention", "ALTER TABLE focus_checklists RENAME COLUMN settlement_sequence TO fixture_sequence", "Read retained checklist history evidence", "settlement_sequence"},
		{"history prepare", "ALTER TABLE focus_checklists RENAME COLUMN opportunity TO fixture_opportunity", "Prepare checklist history", "opportunity"},
		{"history scan", "", "Read checklist history", "created_at_ms"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := bindingFixture(t)
			ctx := t.Context()
			if tc.fault != "" {
				editResumeFixture(t, store, tc.fault)
			} else {
				editResumeFixture(t, store, "PRAGMA ignore_check_constraints=ON")
				editResumeFixture(t, store, `INSERT INTO focus_checklists
					(id,identity_id,attempt_token,through_sequence,state,created_at_ms,opportunity)
					VALUES(?,?,?,1,'claimed',-1,'turn_boundary')`, digestTestChecklist, bindingOwnerID, digestTestToken)
				if tc.name == "history scan" {
					editResumeFixture(t, store, `UPDATE focus_checklists SET
						state='delivered',settlement_sequence=1,settled_at_ms=12000 WHERE id=?`, digestTestChecklist)
				}
			}
			err := store.transact(ctx, true, func(r records) error {
				switch tc.name {
				case "exact checklist":
					_, err := exactDigest(r, bindingOwnerID, digestTestChecklist)
					return err
				case "stranded claim":
					_, err := digestStale(r, bindingOwnerID, 22000)
					return err
				default:
					_, err := readDigestHistory(r, core.DigestChecklistQuery{IdentityID: bindingOwnerID, NowMs: 22000, Limit: 1})
					return err
				}
			})
			if err == nil || err.Error() != tc.operation+" failed" {
				t.Fatalf("read error = %v, want %q", err, tc.operation+" failed")
			}
			if cause := errors.Unwrap(err); cause == nil || !strings.Contains(cause.Error(), tc.cause) {
				t.Fatalf("read cause = %v, want detail %q", cause, tc.cause)
			}
		})
	}
}

func TestDigestLaunchRechecksAndReapsStrandedTurn(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	request, _ := seedDigestRequest(t, store, 1, false)
	if _, err := store.db.ExecContext(ctx, `UPDATE bindings SET runtime_state='running',last_transition='started',
		runtime_pid=601,runtime_start_identity='runtime',launch_owner_pid=600,launch_owner_start_identity='owner',
		observed_provider_session_id='session' WHERE id=?`, binding.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO identity_session_preferences
		(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id)
		VALUES (?,'claude','claude','default','session')`, bindingOwnerID); err != nil {
		t.Fatal(err)
	}
	var running *core.Binding
	if err := store.transact(ctx, true, func(r records) error {
		var err error
		running, err = r.Bindings().FindByIdentity(bindingOwnerID)
		return err
	}); err != nil || running == nil {
		t.Fatalf("running: %+v %v", running, err)
	}
	fence := core.DigestLaunchFence{Expected: *running, Driver: core.DriverClaude, ProviderSession: "session"}
	q := core.DigestClaim{IdentityID: bindingOwnerID, ChecklistID: digestTestChecklist, AttemptToken: digestTestToken,
		Opportunity: core.DigestOpportunityTurnBoundary, Kind: core.DigestProjectionFull, NowMs: 12000, Launch: &fence}
	if got, err := store.Claim(ctx, q); err != nil || got == nil {
		t.Fatalf("exact launch: %+v %v", got, err)
	}
	if changed, err := store.SettleStalledIdle(ctx, bindingOwnerID, q.NowMs+staleIdleClaimMs); err != nil || changed {
		t.Fatalf("idle recovery touched a Stop claim: %t %v", changed, err)
	}
	q.ChecklistID, q.AttemptToken, q.NowMs = digestTestNext, digestTestNextToken, 21999
	if got, err := store.Claim(ctx, q); err != nil || got != nil {
		t.Fatalf("unexpired active claim replaced: %+v %v", got, err)
	}
	q.NowMs = 22000
	preview, err := store.ClaimableItems(ctx, core.DigestClaimableQuery{IdentityID: bindingOwnerID, NowMs: q.NowMs, Limit: 1, Opportunity: q.Opportunity})
	if err != nil || len(preview.Items) != 1 || preview.Items[0].RequestID != request {
		t.Fatalf("reoffer preview: %+v %v", preview, err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE identity_session_preferences SET provider_session_id='new-session' WHERE identity_id=?", bindingOwnerID); err != nil {
		t.Fatal(err)
	}
	_, err = store.Claim(ctx, q)
	requireRequestFailure(t, err, "DIGEST_ATTEMPT_MISMATCH", 5)
	if _, err := store.db.ExecContext(ctx, "UPDATE identity_session_preferences SET provider_session_id='session' WHERE identity_id=?", bindingOwnerID); err != nil {
		t.Fatal(err)
	}
	got, err := store.Claim(ctx, q)
	if err != nil || got == nil || got.ID != digestTestNext || got.ThroughSequence != preview.Items[0].Sequence {
		t.Fatalf("stranded prefix: %+v %v", got, err)
	}
	assertDisciplineCount(t, store, 1)
	h, err := store.ReadHistory(ctx, core.DigestChecklistQuery{IdentityID: bindingOwnerID, NowMs: q.NowMs, Limit: 10})
	if err != nil || len(h.Checklists) != 1 || h.Checklists[0].Outcome != core.DigestStateUncertain || h.Checklists[0].RetainedCount != 0 {
		t.Fatalf("stranded settlement: %+v %v", h, err)
	}
	settle := core.DigestSettlement{IdentityID: q.IdentityID, ChecklistID: q.ChecklistID, AttemptToken: q.AttemptToken,
		Outcome: core.DigestStateDelivered, MessageStarted: true, NowMs: 22100}
	if changed, err := store.Settle(ctx, settle); err != nil || !changed {
		t.Fatalf("verified delivered handoff: %v %v", changed, err)
	}
	var confirmation uint64
	if err := store.db.QueryRowContext(ctx, "SELECT confirmed_at_ms FROM focus_checklists WHERE id=?", got.ID).Scan(&confirmation); err != nil || confirmation != settle.NowMs {
		t.Fatalf("atomic handoff confirmation: %d %v", confirmation, err)
	}
}

func TestStopDigestLaunchClaimElectsSummaryBeforeFittedFull(t *testing.T) {
	parallelStorageFixture(t)
	// Native storage/digest_hook.rs::claim_digest_for_launch attempts the
	// incoming summary and falls through to the fitted full prefix.
	for _, tc := range []struct {
		name         string
		clock        uint64
		fenceFailure DigestLaunchFenceFailure
		changeFence  func(*core.DigestLaunchFence)
		withoutStop  bool
		unfitted     bool
		want         core.DigestProjection
	}{
		{name: "summary before fitted full", want: core.DigestProjectionIncomingSummary},
		{name: "wake clock blocks summary", clock: 13000, want: core.DigestProjectionFull},
		{name: "changed binding session", fenceFailure: DigestLaunchBindingChanged, changeFence: func(f *core.DigestLaunchFence) {
			f.ProviderSession = "new-session"
		}},
		{name: "changed exact binding", fenceFailure: DigestLaunchBindingChanged, changeFence: func(f *core.DigestLaunchFence) {
			f.Expected.PanePID++
		}},
		{name: "changed remembered session", fenceFailure: DigestLaunchRememberedChanged},
		{name: "ordinary claim", withoutStop: true, want: core.DigestProjectionFull},
		{name: "no fitted prefix", unfitted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			store := bindingFixture(t)
			binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
			notice, _ := seedDigestRequest(t, store, 1, false)
			seedDigestRequest(t, store, 2, true)
			editResumeFixture(t, store, "UPDATE focus_items SET kind='result',source='result' WHERE request_id=?", notice)
			editResumeFixture(t, store, `UPDATE bindings SET runtime_state='running',last_transition='started',
				runtime_pid=601,runtime_start_identity='runtime',launch_owner_pid=600,launch_owner_start_identity='owner',
				observed_provider_session_id='session' WHERE id=?`, binding.ID)
			editResumeFixture(t, store, `INSERT INTO identity_session_preferences
				(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id)
				VALUES (?,'claude','claude','default','session')`, bindingOwnerID)
			editResumeFixture(t, store, "INSERT INTO orchestration_pending_wakes(identity_id,released_classes,released_at_ms) VALUES (?,3,11000)", bindingOwnerID)
			if tc.clock != 0 {
				editResumeFixture(t, store, "INSERT INTO orchestration_wake_clock(id,next_admission_ms) VALUES(1,?)", tc.clock)
			}
			if _, err := store.SyncReceiving(ctx, core.DigestReceivingWrite{
				Enabled: true, Default: core.OrchReceiving{Mode: core.OrchReceivingAuto},
			}); err != nil {
				t.Fatal(err)
			}
			running := resumeFixtureSnapshot(t, store, bindingOwnerID).PriorBinding
			fence := core.DigestLaunchFence{Expected: *running, Driver: core.DriverClaude, ProviderSession: "session"}
			var through uint64
			if err := store.db.QueryRowContext(ctx, "SELECT sequence FROM focus_items WHERE request_id=?", notice).Scan(&through); err != nil {
				t.Fatal(err)
			}
			q := core.DigestClaim{IdentityID: bindingOwnerID, ChecklistID: digestTestChecklist, AttemptToken: digestTestToken,
				Opportunity: core.DigestOpportunityTurnBoundary, Kind: core.DigestProjectionFull, NowMs: 12000,
				Launch: &fence, ThroughLimit: &through}
			if tc.fenceFailure == DigestLaunchRememberedChanged {
				editResumeFixture(t, store, "UPDATE identity_session_preferences SET provider_session_id='new-session' WHERE identity_id=?", bindingOwnerID)
			}
			if tc.changeFence != nil {
				tc.changeFence(&fence)
			}
			if tc.withoutStop {
				q.Launch = nil
			}
			if tc.unfitted {
				q.ThroughLimit = new(uint64(0))
			}
			totalWrites := func() int64 {
				t.Helper()
				// The storage pool has one connection. SQLite counts DML here
				// even if the claim transaction ultimately rolls it back.
				var count int64
				if err := store.db.QueryRowContext(ctx, "SELECT total_changes()").Scan(&count); err != nil {
					t.Fatal(err)
				}
				return count
			}
			before := totalWrites()
			got, err := store.Claim(ctx, q)
			if tc.fenceFailure != 0 {
				failure := requireRequestFailure(t, err, "DIGEST_ATTEMPT_MISMATCH", 5)
				wantFailure := core.RequestFailure{
					Code: "DIGEST_ATTEMPT_MISMATCH", Status: 5,
					Message: "Digest operation refused; inspect the current policy or checklist before retrying.",
				}
				if err != tc.fenceFailure || *failure != wantFailure ||
					err.Error() != failure.Error() || totalWrites() != before {
					t.Fatalf("fence refusal = %T %v, want %d and no writes", err, err, tc.fenceFailure)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if got != nil {
					t.Fatalf("ineligible Stop claim = %+v", got)
				}
			} else if got == nil || got.ID != q.ChecklistID || got.AttemptToken != q.AttemptToken ||
				got.CreatedAtMs != q.NowMs || got.Projection != tc.want {
				t.Fatalf("Stop claim = %+v, want %s", got, tc.want)
			}
			wantClock := tc.clock
			if tc.want == core.DigestProjectionIncomingSummary {
				if got.ThroughSequence <= through || got.Summary == nil ||
					got.Summary.IncomingCount != 1 || got.Summary.UrgentCount != 1 {
					t.Fatalf("fitted full limit truncated summary members: %+v", got)
				}
				wantClock = q.NowMs + core.OrchWakeSpacingMs
			}
			if tc.want == core.DigestProjectionFull && (got.ThroughSequence != through || got.Summary != nil) {
				t.Fatalf("full fallback changed the fitted prefix: %+v", got)
			}
			if clock, err := store.WakeAdmissionMs(ctx); err != nil || clock != wantClock {
				t.Fatalf("wake admission clock = %d, %v, want %d", clock, err, wantClock)
			}
			var claimed bool
			if err := store.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM focus_checklists)").Scan(&claimed); err != nil || claimed != (tc.want != "") {
				t.Fatalf("durable claim = %t, %v", claimed, err)
			}
			if got != nil {
				before := totalWrites()
				if replayed, err := store.Claim(ctx, q); err != nil || replayed != nil || totalWrites() != before {
					t.Fatalf("claim replay wrote or granted transport: %+v, %v", replayed, err)
				}
				q.AttemptToken = digestTestNextToken
				conflict, err := store.Claim(ctx, q)
				failure := requireRequestFailure(t, err, "DIGEST_ATTEMPT_MISMATCH", 5)
				if err != failure || conflict != nil || totalWrites() != before {
					t.Fatalf("plain attempt conflict = %+v, %T %v, or wrote state", conflict, err, err)
				}
				if got.Projection == core.DigestProjectionIncomingSummary {
					q.ChecklistID = digestTestNext
					q.NowMs += 10000
					if _, err := store.Claim(ctx, q); err != nil {
						t.Fatal(err)
					}
					assertDisciplineCount(t, store, 1)
					changed, err := store.Settle(ctx, core.DigestSettlement{IdentityID: got.IdentityID, ChecklistID: got.ID, AttemptToken: got.AttemptToken, Outcome: core.DigestStateUncertain, NowMs: q.NowMs + 1})
					if err != nil || changed {
						t.Fatal("stale summary settled twice", changed, err)
					}
					assertDisciplineCount(t, store, 1)
				}
			}
		})
	}
}

func TestDigestWakeHandoffIsExactAndSurvivesPasteSettlement(t *testing.T) {
	ctx := t.Context()
	store := bindingFixture(t)
	request, _ := seedDigestRequest(t, store, 1, false)
	batch, err := store.Claim(ctx, core.DigestClaim{
		IdentityID: bindingOwnerID, ChecklistID: digestTestChecklist, AttemptToken: digestTestToken,
		Kind: core.DigestProjectionFull, Opportunity: core.DigestOpportunityIdle, NowMs: 11000,
	})
	if err != nil || batch == nil {
		t.Fatalf("wake claim = %+v, %v", batch, err)
	}
	query := core.DigestChecklistQuery{IdentityID: bindingOwnerID, ChecklistID: &batch.ID, NowMs: 11100, Limit: 10}
	assertOpen := func(identity core.IdentityID, want bool) {
		t.Helper()
		query.IdentityID = identity
		page, err := store.ReadDigestPromptHandoff(ctx, query)
		open := len(page.Items) == 1 && page.Items[0].RequestID == request
		if err != nil || open != want || (!want && len(page.Items) != 0) {
			t.Fatalf("checklist for %q = %+v, %v, want open=%t", identity, page, err, want)
		}
	}
	assertOpen(bindingOtherID, false)
	if confirmed, err := store.ConfirmDigestPromptHandoff(ctx, core.DigestPromptHandoff{IdentityID: bindingOtherID, ChecklistID: batch.ID, NowMs: 11100}); err != nil || confirmed {
		t.Fatal(confirmed, err)
	}
	assertOpen(bindingOwnerID, true)
	if confirmed, err := store.ConfirmDigestPromptHandoff(ctx, core.DigestPromptHandoff{IdentityID: bindingOwnerID, ChecklistID: batch.ID, NowMs: 11100}); err != nil || !confirmed {
		t.Fatal(confirmed, err)
	}
	assertOpen(bindingOwnerID, false)
	if changed, err := store.SettleDigestWakeLine(ctx, core.DigestSettlement{
		IdentityID: bindingOwnerID, ChecklistID: batch.ID, AttemptToken: batch.AttemptToken,
		Outcome: core.DigestStateDelivered, NowMs: 11200,
	}); err != nil || !changed {
		t.Fatalf("settle wake = %t, %v", changed, err)
	}
	assertDisciplineCount(t, store, 1)
	var confirmed uint64
	if err := store.db.QueryRowContext(ctx, "SELECT confirmed_at_ms FROM focus_checklists WHERE id=?", batch.ID).
		Scan(&confirmed); err != nil || confirmed != 11100 {
		t.Fatalf("settlement changed prompt confirmation to %d, %v", confirmed, err)
	}
	assertOpen(bindingOwnerID, false)
}

func seedDigestHoldPlan(t testing.TB, s *Storage, pattern string) {
	t.Helper()
	if _, err := s.db.ExecContext(t.Context(), `INSERT INTO orchestration_plans(id,name,revision,priority,enabled,schedule,fields)
		VALUES (?,'Hold by name',1,1,1,'{"kind":"always"}','{"receiving":{"mode":"hold"}}')`, orchPlanID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(t.Context(), `INSERT INTO orchestration_plan_targets(plan_id,position,target)
		VALUES (?,0,json_object('kind','pattern','pattern',?))`, orchPlanID, pattern); err != nil {
		t.Fatal(err)
	}
}

// BenchmarkDigestTickReads measures the two ordered batch reads in a steady
// Digest observation, with a published auto policy and no messages due.
func BenchmarkDigestTickReads(b *testing.B) {
	for _, tc := range []struct {
		size int
		plan bool
	}{{1, false}, {32, false}, {256, false}, {32, true}} {
		size := tc.size
		name := fmt.Sprintf("members=%d", size)
		if tc.plan {
			name += "/plan"
		}
		b.Run(name, func(b *testing.B) {
			ctx := b.Context()
			s := testStorage(b)
			if tc.plan {
				seedDigestHoldPlan(b, s, "agent-1*")
			}
			q := core.DigestIdentityQuery{NowMs: 60000}
			err := s.transact(ctx, false, func(r records) error {
				for n := range size {
					id := core.IdentityID(fmt.Sprintf("020b1600-4d94-4f36-91e0-%012d", n))
					name := fmt.Sprintf("agent-%d", n)
					if err := r.Identities().Insert(core.Identity{ID: id, Name: core.Name(name), CanonicalName: name, Lifetime: "saved"}, 1000); err != nil {
						return err
					}
					q.IdentityIDs = append(q.IdentityIDs, id)
				}
				return nil
			})
			if err != nil {
				b.Fatal(err)
			}
			if _, err := s.SyncReceiving(ctx, core.DigestReceivingWrite{Enabled: true, Default: core.OrchReceiving{Mode: core.OrchReceivingAuto}}); err != nil {
				b.Fatal(err)
			}
			for _, id := range q.IdentityIDs {
				if _, err := s.WritePolicy(ctx, core.DigestPolicyWrite{IdentityID: id, OwnerID: id, SetterID: id, NowMs: 1000, UntilMs: 120000}); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportAllocs()
			for b.Loop() {
				policies, err := s.ReadPolicies(ctx, q)
				if err != nil || len(policies) != size {
					b.Fatal("policy batch", err)
				}
				stats, err := s.ReadStats(ctx, q)
				if err != nil || len(stats) != size {
					b.Fatal("stats batch", err)
				}
				for i, row := range stats {
					if row.IdentityID != q.IdentityIDs[i] || row.DueCount != 0 || policies[i].Policy == nil {
						b.Fatal("incorrect observation", row)
					}
				}
			}
		})
	}
}

func TestDigestStatsRechecksSchemaAndKeepsMemberCountersSeparate(t *testing.T) {
	parallelStorageFixture(t)
	s := bindingFixture(t)
	ctx := t.Context()
	request, _ := seedDigestRequest(t, s, 1, false)
	q := core.DigestIdentityQuery{IdentityIDs: []core.IdentityID{bindingOtherID, bindingOwnerID, bindingOwnerID}, NowMs: 11000}
	for _, id := range q.IdentityIDs[:2] {
		if _, err := s.WritePolicy(ctx, core.DigestPolicyWrite{IdentityID: id, OwnerID: id, SetterID: id, UntilMs: 30000, NowMs: q.NowMs}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(due uint64) {
		t.Helper()
		got, err := s.ReadStats(ctx, q)
		if err != nil || len(got) != 3 || got[0].IdentityID != bindingOtherID || got[0].HeldCount != 0 || got[1].IdentityID != bindingOwnerID || got[1].HeldCount != 1 || got[1].DueCount != due || !reflect.DeepEqual(got[1], got[2]) {
			t.Fatalf("want owner due count %d, got %+v, %v", due, got, err)
		}
	}
	check(0)
	if _, err := s.MarkDue(ctx, core.DigestDueQuery{IdentityID: bindingOwnerID, NowMs: q.NowMs}); err != nil {
		t.Fatal(err)
	}
	check(1)
	// The next read must see the low-priority deferral. A later
	// incompatible schema change must fail closed.
	editResumeFixture(t, s, "INSERT INTO digest_priorities VALUES (?,'low','low',20000)", request)
	check(0)
	q.NowMs = 20000
	check(1)
	editResumeFixture(t, s, "DROP INDEX digest_rule_events_window")
	_, err := s.ReadStats(ctx, q)
	requireRequestFailure(t, err, "DIGEST_STORAGE_INCOMPATIBLE", 1)
}

func TestDigestStatsResolvesEachMemberInTheCurrentSnapshot(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	s := bindingFixture(t)
	seedDigestRequest(t, s, 1, false)
	q := core.DigestIdentityQuery{IdentityIDs: []core.IdentityID{bindingOtherID, bindingOwnerID, bindingOwnerID}, NowMs: 11000}
	for _, id := range q.IdentityIDs[:2] {
		if _, err := s.WritePolicy(ctx, core.DigestPolicyWrite{IdentityID: id, OwnerID: id, SetterID: id, UntilMs: 30000, NowMs: q.NowMs}); err != nil {
			t.Fatal(err)
		}
	}
	settings := core.DigestReceivingWrite{
		Enabled: true, Default: core.OrchReceiving{Mode: core.OrchReceivingAuto},
		Members: []core.DigestReceivingMember{{IdentityID: bindingOwnerID, Receiving: core.OrchReceiving{Mode: core.OrchReceivingDirect}}},
	}
	if _, err := s.SyncReceiving(ctx, settings); err != nil {
		t.Fatal(err)
	}
	check := func(due, next uint64) {
		t.Helper()
		rows, err := s.ReadStats(ctx, q)
		if err != nil || len(rows) != 3 || rows[0].IdentityID != bindingOtherID || rows[0].HeldCount != 0 ||
			rows[1].IdentityID != bindingOwnerID || rows[1].HeldCount != 1 || rows[1].DueCount != due ||
			rows[1].NextEligibleAtMs == nil || *rows[1].NextEligibleAtMs != next || !reflect.DeepEqual(rows[1], rows[2]) {
			t.Fatalf("want owner due %d at %d, got %+v, %v", due, next, rows, err)
		}
	}
	check(1, q.NowMs)
	editResumeFixture(t, s, "INSERT INTO orchestration_focus VALUES (?,1,10000,13000)", bindingOwnerID)
	check(0, 13000)
	q.NowMs = 13000
	check(1, q.NowMs)
	seedDigestHoldPlan(t, s, "Ali*")
	check(0, 30000)
	settings.Enabled, settings.ExpectedRevision = false, 1
	if _, err := s.SyncReceiving(ctx, settings); err != nil {
		t.Fatal(err)
	}
	check(1, q.NowMs)
}

func TestDigestStatsOnlyReadsFocusForActivePolicies(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	s := bindingFixture(t)
	q := core.DigestIdentityQuery{IdentityIDs: []core.IdentityID{bindingOwnerID, bindingOtherID}, NowMs: 11000}
	activate := func(id core.IdentityID) {
		t.Helper()
		if _, err := s.WritePolicy(ctx, core.DigestPolicyWrite{IdentityID: id, OwnerID: id, SetterID: id, UntilMs: 30000, NowMs: q.NowMs}); err != nil {
			t.Fatal(err)
		}
	}
	activate(bindingOwnerID)
	editResumeFixture(t, s, "PRAGMA ignore_check_constraints=ON")
	editResumeFixture(t, s, "INSERT INTO orchestration_focus VALUES (?,1,10000,-1)", bindingOtherID)
	if rows, err := s.ReadStats(ctx, q); err != nil || len(rows) != 2 {
		t.Fatalf("unrelated focus affected stats: %+v, %v", rows, err)
	}
	activate(bindingOtherID)
	if rows, err := s.ReadStats(ctx, q); err == nil || rows != nil {
		t.Fatalf("invalid active focus was ignored: %+v, %v", rows, err)
	}
}
