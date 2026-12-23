package storage

import (
	"fmt"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const waitingTestNow = 700000

// waitingFixture has a member with an active policy that nothing releases early.
func waitingFixture(t *testing.T) (*Storage, *RequestService, *requestClock) {
	t.Helper()
	store := holdStorageFixture(t)
	editResumeFixture(t, store, "UPDATE focus_policies SET until_ms=900000,max_hold_ms=300000 WHERE identity_id=?", bindingOwnerID)
	clock := &requestClock{ms: 11000}
	return store, NewRequestService(store, clock), clock
}

const waitingTestLowMs = 60000

// seedReply answers an ordinary request the member sent.
func seedReply(t *testing.T, service *RequestService, id core.RequestID, quiet bool) core.RequestID {
	t.Helper()
	return seedReplyTo(t, service, id, quiet, "")
}

// seedLowReply answers a low request the member sent, which waits waitingTestLowMs.
func seedLowReply(t *testing.T, service *RequestService, id core.RequestID, quiet bool) core.RequestID {
	t.Helper()
	return seedReplyTo(t, service, id, quiet, "low")
}

func seedReplyTo(t *testing.T, service *RequestService, id core.RequestID, quiet bool, priority string) core.RequestID {
	t.Helper()
	in := optIntoRequestHold(holdRequest())
	in.RequestID, in.AttemptID = id, core.AttemptID("a_"+string(id))
	in.Originator.IdentityID, in.Recipient, in.Route.Recipient = in.Recipient, in.Originator.IdentityID, in.Originator.IdentityID
	in.Wait = false
	if priority == "low" {
		in.DeliveryPolicy.Priority, in.DeliveryPolicy.LowMaxWaitMs = priority, waitingTestLowMs
	}
	reply := enqueueQuietReplyFixture(t, service, in)
	submit := service.SubmitResponseWithHint
	if quiet {
		submit = service.SubmitQuietResponseWithHint
	}
	if _, hint, err := submit(t.Context(), reply, nil); err != nil || hint != nil {
		t.Fatalf("reply: %+v %v", hint, err)
	}
	return id
}

func readWaiting(t *testing.T, s *Storage, now uint64) core.DigestStats {
	t.Helper()
	q := core.DigestIdentityQuery{IdentityIDs: []core.IdentityID{bindingOwnerID}, NowMs: now}
	stats, err := s.ReadStats(t.Context(), q)
	if err != nil || len(stats) != 1 {
		t.Fatalf("stats: %+v %v", stats, err)
	}
	views, err := s.ReadPolicies(t.Context(), q)
	if err != nil || len(views) != 1 || views[0].HeldCount != stats[0].HeldCount {
		t.Fatalf("policy view and stats disagree: %+v %+v %v", views, stats, err)
	}
	if (stats[0].HeldCount == 0) != (stats[0].OldestHeldAgeMs == nil) {
		t.Fatalf("count and oldest age disagree: %+v", stats[0])
	}
	page, err := s.ReadChecklist(t.Context(), core.DigestChecklistQuery{IdentityID: bindingOwnerID, NowMs: now, Limit: 128})
	if err != nil || page.Total != stats[0].HeldCount || uint64(len(page.Items)) != page.Total {
		t.Fatalf("held list and count disagree: %+v %+v %v", page, stats[0], err)
	}
	return stats[0]
}

func TestDigestHeldCountIsWhatStillWaits(t *testing.T) {
	parallelStorageFixture(t)
	for _, tc := range []struct {
		name string
		seed func(*testing.T, *Storage, *RequestService)
		held uint64
	}{
		{"open request", func(t *testing.T, s *Storage, _ *RequestService) { seedDigestRequest(t, s, 1, false) }, 1},
		{"answered request", func(t *testing.T, s *Storage, svc *RequestService) {
			id, receipt := seedDigestRequest(t, s, 1, false)
			if _, err := svc.SubmitResponse(t.Context(), core.SubmitResponse{RequestID: id, Receipt: receipt, Body: "Done."}); err != nil {
				t.Fatal(err)
			}
		}, 0},
		{"withdrawn request", func(t *testing.T, s *Storage, _ *RequestService) {
			id, _ := seedDigestRequest(t, s, 1, false)
			editResumeFixture(t, s, "UPDATE request_attempts SET withdrawn_at_ms=11000,withdrawal_reason='cancelled' WHERE request_id=?", id)
		}, 0},
		{"reply", func(t *testing.T, _ *Storage, svc *RequestService) { seedReply(t, svc, noticeTestID, false) }, 1},
		{"read reply", func(t *testing.T, _ *Storage, svc *RequestService) {
			seedReply(t, svc, noticeTestID, false)
			if _, err := svc.AckAllX(t.Context(), bindingOwnerID, core.XOutgoing); err != nil {
				t.Fatal(err)
			}
		}, 0},
		{"quiet reply", func(t *testing.T, _ *Storage, svc *RequestService) { seedReply(t, svc, noticeTestID, true) }, 0},
		{"quiet reply to a low request", func(t *testing.T, _ *Storage, svc *RequestService) { seedLowReply(t, svc, noticeTestID, true) }, 1},
		{"quiet reply behind an open request", func(t *testing.T, s *Storage, svc *RequestService) {
			seedReply(t, svc, noticeTestID, true)
			seedDigestRequest(t, s, 1, false)
		}, 1},
		{"person", func(t *testing.T, s *Storage, _ *RequestService) {
			seedDigestRequest(t, s, 1, false)
			editResumeFixture(t, s, "INSERT INTO identity_metadata VALUES (?,'user','true')", bindingOwnerID)
		}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, svc, _ := waitingFixture(t)
			tc.seed(t, s, svc)
			if got := readWaiting(t, s, 12000); got.HeldCount != tc.held {
				t.Fatalf("held %d, want %d", got.HeldCount, tc.held)
			}
			due, err := s.MarkDue(t.Context(), core.DigestDueQuery{IdentityID: bindingOwnerID, NowMs: 12000})
			if err != nil || due.HeldCount != tc.held || (due.ThroughSequence == 0) != (tc.held == 0) {
				t.Fatalf("due range: %+v %v", due, err)
			}
		})
	}
}

// A reply to a low request arrives, quiet or not. The quiet one keeps the
// request's wait, counted from its own arrival, and then goes out by itself.
func TestDigestReplyToLowRequestArrives(t *testing.T) {
	parallelStorageFixture(t)
	const arrived = 11000
	for _, tc := range []struct {
		name       string
		quiet      bool
		at, due    uint64
		low        uint64
		deadlineMs uint64
	}{
		{"ordinary", false, waitingTestNow, 1, 0, 0},
		{"quiet before its wait", true, arrived + waitingTestLowMs - 1, 0, 1, arrived + waitingTestLowMs},
		{"quiet past its wait", true, arrived + waitingTestLowMs, 1, 1, arrived + waitingTestLowMs},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			s, svc, _ := waitingFixture(t)
			id := seedLowReply(t, svc, noticeTestID, tc.quiet)
			if !tc.quiet {
				if _, err := s.MarkDue(ctx, core.DigestDueQuery{IdentityID: bindingOwnerID, NowMs: tc.at}); err != nil {
					t.Fatal(err)
				}
			}
			got := readWaiting(t, s, tc.at)
			if got.HeldCount != 1 || got.DueCount != tc.due || got.LowCount != tc.low ||
				tc.deadlineMs != 0 && (got.LowDeadlineMs == nil || *got.LowDeadlineMs != tc.deadlineMs) {
				t.Fatalf("stats: %+v", got)
			}
			wakes, err := s.DigestHeldWakes(ctx, core.DigestDueQuery{IdentityID: bindingOwnerID, NowMs: tc.at})
			if err != nil || wakes != (tc.due == 1) {
				t.Fatalf("wakes %t %v", wakes, err)
			}
			for _, op := range []core.DigestOpportunity{core.DigestOpportunityIdle, core.DigestOpportunityTurnBoundary} {
				page, err := s.ClaimableItems(ctx, core.DigestClaimableQuery{IdentityID: bindingOwnerID, Opportunity: op, Limit: 128, NowMs: tc.at})
				if err != nil || tc.quiet && uint64(len(page.Items)) != tc.due || tc.quiet && tc.due == 1 && page.Items[0].RequestID != id {
					t.Fatalf("%s: %+v %v", op, page, err)
				}
			}
			claim, err := s.Claim(ctx, core.DigestClaim{IdentityID: bindingOwnerID, Opportunity: core.DigestOpportunityIdle, Kind: core.DigestProjectionFull,
				ChecklistID: digestTestChecklist, AttemptToken: digestTestToken, NowMs: tc.at})
			if err != nil || (claim != nil) != (tc.due == 1) {
				t.Fatalf("claim: %+v %v", claim, err)
			}
		})
	}
}

func TestDigestOverdueLowRequestIsDue(t *testing.T) {
	parallelStorageFixture(t)
	s, svc, clock := waitingFixture(t)
	clock.ms = 21000
	in := optIntoRequestHold(holdRequest())
	in.Wait = false
	in.DeliveryPolicy.Priority, in.DeliveryPolicy.LowMaxWaitMs = "low", 60000
	if p, err := svc.Enqueue(t.Context(), in); err != nil || p.DigestUntilMs == nil || *p.DigestUntilMs != 81000 {
		t.Fatalf("low: %+v %v", p, err)
	}
	for _, tc := range []struct{ at, due uint64 }{{80999, 0}, {81000, 1}, {waitingTestNow, 1}} {
		if got := readWaiting(t, s, tc.at); got.HeldCount != 1 || got.LowCount != 1 || got.DueCount != tc.due {
			t.Fatalf("at %d: %+v", tc.at, got)
		}
	}
}

// An old quiet reply must not make fresh ordinary work look old: tick paces on
// the oldest arrival that waits.
func TestDigestQuietReplyDoesNotAgeWaitingWork(t *testing.T) {
	parallelStorageFixture(t)
	s, svc, clock := waitingFixture(t)
	seedReply(t, svc, noticeTestID, true)
	clock.ms = waitingTestNow
	in := optIntoRequestHold(holdRequest())
	in.Wait = false
	in.DeliveryPolicy.Priority, in.DeliveryPolicy.LowMaxWaitMs = "low", 60000
	if _, err := svc.Enqueue(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	got := readWaiting(t, s, waitingTestNow+100)
	if got.HeldCount != 1 || got.OldestHeldAgeMs == nil || *got.OldestHeldAgeMs != 100 || got.LowCount != 1 || got.OldestNonLowAtMs != nil {
		t.Fatalf("quiet reply changed the pace: %+v", got)
	}
}

// A quiet reply goes along with the next checklist, at a turn end or when idle,
// and with a watermark that ends before it.
func TestDigestQuietReplyJoinsNextChecklist(t *testing.T) {
	parallelStorageFixture(t)
	for _, op := range []core.DigestOpportunity{core.DigestOpportunityTurnBoundary, core.DigestOpportunityIdle} {
		t.Run(string(op), func(t *testing.T) {
			ctx := t.Context()
			s, svc, _ := waitingFixture(t)
			opener, _ := seedDigestRequest(t, s, 1, false)
			if _, err := s.MarkDue(ctx, core.DigestDueQuery{IdentityID: bindingOwnerID, NowMs: 21000}); err != nil {
				t.Fatal(err)
			}
			quiet := seedReply(t, svc, noticeTestID, true)
			page, err := s.ClaimableItems(ctx, core.DigestClaimableQuery{IdentityID: bindingOwnerID, Opportunity: op, Limit: 128, NowMs: 21000})
			if err != nil || len(page.Items) != 2 || page.Items[0].RequestID != opener || page.Items[1].RequestID != quiet {
				t.Fatalf("preview: %+v %v", page, err)
			}
			claim, err := s.Claim(ctx, core.DigestClaim{IdentityID: bindingOwnerID, Opportunity: op, Kind: core.DigestProjectionFull,
				ChecklistID: digestTestChecklist, AttemptToken: digestTestToken, NowMs: 21000})
			if err != nil || claim == nil {
				t.Fatalf("claim: %+v %v", claim, err)
			}
			sealed, err := s.ReadChecklist(ctx, core.DigestChecklistQuery{IdentityID: bindingOwnerID, ChecklistID: &claim.ID, Limit: 128, NowMs: 21000})
			if err != nil || len(sealed.Items) != 2 {
				t.Fatalf("sealed: %+v %v", sealed, err)
			}
		})
	}
}

// Old quiet replies can fill a page. They must never keep a request behind them
// from starting the delivery.
func TestDigestQuietPrefixDoesNotStallTurnEnd(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	s, svc, _ := waitingFixture(t)
	seedReply(t, svc, noticeTestID, true)
	opener, _ := seedDigestRequest(t, s, 1, false)
	page, err := s.ClaimableItems(ctx, core.DigestClaimableQuery{IdentityID: bindingOwnerID, Opportunity: core.DigestOpportunityTurnBoundary, Limit: 1, NowMs: 21000})
	if err != nil || len(page.Items) != 1 || page.Items[0].RequestID != opener {
		t.Fatalf("preview: %+v %v", page, err)
	}
	claim, err := s.Claim(ctx, core.DigestClaim{IdentityID: bindingOwnerID, Opportunity: core.DigestOpportunityTurnBoundary, Kind: core.DigestProjectionFull,
		ChecklistID: digestTestChecklist, AttemptToken: digestTestToken, FromSequence: page.Items[0].Sequence, ThroughLimit: &page.Items[0].Sequence, NowMs: 21000})
	if err != nil || claim == nil {
		t.Fatalf("claim: %+v %v", claim, err)
	}
}

// Every way a message can end takes it out of the count, and the count is
// always what Core still delivers when everything is due.
func TestDigestHeldCountMatchesWhatCoreDelivers(t *testing.T) {
	parallelStorageFixture(t)
	const announcement = core.RequestID("req_5d2c8f1e-3f8a-4d1e-9f43-0c6a7d1b2e55")
	announce := func(t *testing.T, svc *RequestService) {
		t.Helper()
		in := optIntoRequestHold(holdRequest())
		in.RequestID, in.AttemptID, in.Kind, in.Wait = announcement, "a_announcement", core.RequestKindAnnouncement, false
		in.DeliveryPolicy.Priority, in.DeliveryPolicy.LowMaxWaitMs = "low", waitingTestLowMs
		if _, err := svc.Enqueue(t.Context(), in); err != nil {
			t.Fatal(err)
		}
	}
	type fixture struct {
		s       *Storage
		svc     *RequestService
		clock   *requestClock
		request core.RequestID
		receipt core.Receipt
	}
	for _, tc := range []struct {
		name string
		end  func(*testing.T, *fixture)
		held uint64
	}{
		{"nothing ended", func(*testing.T, *fixture) {}, 4},
		{"request answered with a receipt", func(t *testing.T, f *fixture) {
			if _, err := f.svc.SubmitResponse(t.Context(), core.SubmitResponse{RequestID: f.request, Receipt: f.receipt, Body: "Done."}); err != nil {
				t.Fatal(err)
			}
		}, 3},
		{"request answered with tmt answer", func(t *testing.T, f *fixture) {
			if _, err := f.svc.Answer(t.Context(), core.AnswerRequest{Recipient: bindingOwnerID, RequestID: &f.request, Body: "Done."}); err != nil {
				t.Fatal(err)
			}
		}, 3},
		{"request withdrawn", func(t *testing.T, f *fixture) {
			if _, err := f.svc.Withdraw(t.Context(), bindingOtherID, f.request, "cancelled"); err != nil {
				t.Fatal(err)
			}
		}, 3},
		{"no answer accepted any more", func(t *testing.T, f *fixture) {
			editResumeFixture(t, f.s, "UPDATE request_attempts SET expires_at_ms=12000,prepared_at_ms=1 WHERE request_id=?", f.request)
			editResumeFixture(t, f.s, "UPDATE request_attempts SET retention_expires_at_ms=?", waitingTestNow+core.ResponseAcceptanceWindowMs+100000)
			f.clock.ms = waitingTestNow + core.ResponseAcceptanceWindowMs
		}, 1}, // The announcement expires with it, and the quiet answer is too old.
		{"incoming acknowledged", func(t *testing.T, f *fixture) {
			if _, err := f.svc.AckAllX(t.Context(), bindingOwnerID, core.XIncoming); err != nil {
				t.Fatal(err)
			}
		}, 3}, // Only the announcement is settled. The request still wants an answer.
		{"replies acknowledged", func(t *testing.T, f *fixture) {
			if _, err := f.svc.AckAllX(t.Context(), bindingOwnerID, core.XOutgoing); err != nil {
				t.Fatal(err)
			}
		}, 2},
		{"shown by a hook", func(t *testing.T, f *fixture) {
			deliverAll(t, f.s, core.DigestOpportunityIdle, uint64(f.clock.ms))
		}, 0},
		{"resumed under a new session", func(t *testing.T, f *fixture) {
			editResumeFixture(t, f.s, "UPDATE identity_session_preferences SET provider_session_id='next-session' WHERE identity_id=?", bindingOwnerID)
		}, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, svc, clock := waitingFixture(t)
			request, receipt := seedDigestRequest(t, s, 1, false)
			seedReply(t, svc, noticeTestID, false)
			seedLowReply(t, svc, "req_0b7f7d1c-52a5-4c56-8a5c-5bb1f2d6c101", true)
			seedReply(t, svc, "req_0b7f7d1c-52a5-4c56-8a5c-5bb1f2d6c102", true)
			announce(t, svc)
			clock.ms = waitingTestNow
			f := &fixture{s, svc, clock, request, receipt}
			tc.end(t, f)
			now := uint64(clock.ms)
			editResumeFixture(t, s, "UPDATE focus_policies SET until_ms=? WHERE identity_id=?", now+900000, bindingOwnerID)
			if _, err := s.MarkDue(t.Context(), core.DigestDueQuery{IdentityID: bindingOwnerID, NowMs: now}); err != nil {
				t.Fatal(err)
			}
			got := readWaiting(t, s, now)
			page, err := s.ClaimableItems(t.Context(), core.DigestClaimableQuery{IdentityID: bindingOwnerID, Opportunity: core.DigestOpportunityIdle, Limit: 128, NowMs: now})
			if err != nil {
				t.Fatal(err)
			}
			delivered := uint64(0)
			for _, item := range page.Items {
				if item.RequestID != "req_0b7f7d1c-52a5-4c56-8a5c-5bb1f2d6c102" { // a passenger is never counted
					delivered++
				}
			}
			if got.HeldCount != tc.held || got.DueCount != tc.held || delivered != tc.held {
				t.Fatalf("held %d, due %d, deliverable %d, want %d", got.HeldCount, got.DueCount, delivered, tc.held)
			}
		})
	}
}

func deliverAll(t *testing.T, s *Storage, op core.DigestOpportunity, now uint64) {
	t.Helper()
	if _, err := s.MarkDue(t.Context(), core.DigestDueQuery{IdentityID: bindingOwnerID, NowMs: now}); err != nil {
		t.Fatal(err)
	}
	claim, err := s.Claim(t.Context(), core.DigestClaim{IdentityID: bindingOwnerID, Opportunity: op, Kind: core.DigestProjectionFull,
		ChecklistID: digestTestChecklist, AttemptToken: digestTestToken, NowMs: now})
	if err != nil || claim == nil {
		t.Fatalf("claim: %+v %v", claim, err)
	}
	if ok, err := s.Settle(t.Context(), core.DigestSettlement{IdentityID: bindingOwnerID, ChecklistID: claim.ID, AttemptToken: claim.AttemptToken,
		Outcome: core.DigestStateDelivered, MessageStarted: true, NowMs: now}); err != nil || !ok {
		t.Fatalf("settle: %t %v", ok, err)
	}
}

func TestDigestRetiredMemberHoldsNothing(t *testing.T) {
	parallelStorageFixture(t)
	s, svc, _ := waitingFixture(t)
	seedLowReply(t, svc, noticeTestID, true)
	seedDigestRequest(t, s, 1, false)
	if got := readWaiting(t, s, waitingTestNow); got.HeldCount != 2 {
		t.Fatalf("before: %+v", got)
	}
	if err := s.Write(t.Context(), func(tx ports.StoreTx) error {
		identity, err := tx.Identities().FindByID(bindingOwnerID)
		if err != nil || identity == nil {
			return err
		}
		binding, err := tx.Bindings().FindByIdentity(bindingOwnerID)
		if err != nil {
			return err
		}
		ok, err := tx.Identities().Retire(*identity, binding, true, waitingTestNow)
		if err == nil && !ok {
			t.Fatal("not retired")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if stats, err := s.ReadStats(t.Context(), core.DigestIdentityQuery{IdentityIDs: []core.IdentityID{bindingOwnerID}, NowMs: waitingTestNow}); err == nil {
		t.Fatalf("a retired member still reads: %+v", stats)
	}
}

// A wake line that no prompt hook answered lost nothing: replies and
// announcements in it go out again, once.
func TestDigestMissedLineReturnsRepliesAndAnnouncements(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	s, svc, _ := waitingFixture(t)
	reply := seedLowReply(t, svc, noticeTestID, false)
	in := optIntoRequestHold(holdRequest())
	in.RequestID, in.AttemptID, in.Kind, in.Wait = "req_5d2c8f1e-3f8a-4d1e-9f43-0c6a7d1b2e55", "a_announcement", core.RequestKindAnnouncement, false
	in.DeliveryPolicy.Priority, in.DeliveryPolicy.LowMaxWaitMs = "low", waitingTestLowMs
	if _, err := svc.Enqueue(ctx, in); err != nil {
		t.Fatal(err)
	}
	now := uint64(waitingTestNow)
	if _, err := s.MarkDue(ctx, core.DigestDueQuery{IdentityID: bindingOwnerID, NowMs: now}); err != nil {
		t.Fatal(err)
	}
	claim, err := s.Claim(ctx, core.DigestClaim{IdentityID: bindingOwnerID, Opportunity: core.DigestOpportunityIdle, Kind: core.DigestProjectionFull,
		ChecklistID: digestTestChecklist, AttemptToken: digestTestToken, NowMs: now})
	if err != nil || claim == nil {
		t.Fatalf("claim: %+v %v", claim, err)
	}
	if ok, err := s.SettleDigestWakeLine(ctx, core.DigestSettlement{IdentityID: bindingOwnerID, ChecklistID: claim.ID, AttemptToken: claim.AttemptToken,
		Outcome: core.DigestStateDelivered, NowMs: now}); err != nil || !ok {
		t.Fatalf("settle: %t %v", ok, err)
	}
	turnEnd := core.DigestClaimableQuery{IdentityID: bindingOwnerID, Opportunity: core.DigestOpportunityTurnBoundary, Limit: 128, NowMs: now + 1}
	page, err := s.ClaimableItems(ctx, turnEnd)
	if err != nil || len(page.Items) != 2 || page.Items[0].RequestID != reply || page.Items[1].RequestID != in.RequestID {
		t.Fatalf("turn end: %+v %v", page, err)
	}
	const again, token = core.DigestChecklistID("9e0dfb2b-5f0c-4b5c-b5c8-1a0f5f4c3b21"), digestTestNextToken
	claim, err = s.Claim(ctx, core.DigestClaim{IdentityID: bindingOwnerID, Opportunity: core.DigestOpportunityTurnBoundary, Kind: core.DigestProjectionFull,
		ChecklistID: again, AttemptToken: token, ThroughLimit: &page.Items[1].Sequence, NowMs: now + 1})
	if err != nil || claim == nil {
		t.Fatalf("claim: %+v %v", claim, err)
	}
	sealed, err := s.ReadChecklist(ctx, core.DigestChecklistQuery{IdentityID: bindingOwnerID, ChecklistID: &claim.ID, Limit: 128, NowMs: now + 1})
	if err != nil || len(sealed.Items) != 2 {
		t.Fatalf("sealed: %+v %v", sealed, err)
	}
	if ok, err := s.Settle(ctx, core.DigestSettlement{IdentityID: bindingOwnerID, ChecklistID: claim.ID, AttemptToken: claim.AttemptToken,
		Outcome: core.DigestStateDelivered, NowMs: now + 1}); err != nil || !ok {
		t.Fatalf("settle: %t %v", ok, err)
	}
	if page, err := s.ClaimableItems(ctx, turnEnd); err != nil || len(page.Items) != 0 || readWaiting(t, s, now+2).HeldCount != 0 {
		t.Fatalf("offered a third time: %+v %v", page, err)
	}
}

const waitingTestDayMs = uint64(24 * 60 * 60 * 1000)

// keepWaiting keeps the member's policy live and the bodies retained until now.
func keepWaiting(t *testing.T, s *Storage, now uint64) {
	t.Helper()
	editResumeFixture(t, s, "UPDATE focus_policies SET until_ms=? WHERE identity_id=?", now+900000, bindingOwnerID)
	editResumeFixture(t, s, "UPDATE request_attempts SET retention_expires_at_ms=?", now+900000)
	if _, err := s.MarkDue(t.Context(), core.DigestDueQuery{IdentityID: bindingOwnerID, NowMs: now}); err != nil {
		t.Fatal(err)
	}
}

func claimable(t *testing.T, s *Storage, op core.DigestOpportunity, accompany bool, now uint64) []core.RequestID {
	t.Helper()
	page, err := s.ClaimableItems(t.Context(), core.DigestClaimableQuery{IdentityID: bindingOwnerID, Opportunity: op, Limit: 128, NowMs: now, Accompany: accompany})
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]core.RequestID, 0, len(page.Items))
	for _, item := range page.Items {
		ids = append(ids, item.RequestID)
	}
	return ids
}

// An upgrade finds a backlog of old confirmations. None of them opens or joins
// a delivery, and each stays readable.
func TestDigestOldQuietBacklogStaysAway(t *testing.T) {
	parallelStorageFixture(t)
	s, svc, _ := waitingFixture(t)
	var ids []core.RequestID
	for i := range 24 {
		ids = append(ids, seedLowReply(t, svc, core.RequestID(fmt.Sprintf("req_0b7f7d1c-52a5-4c56-8a5c-5bb1f2d6c1%02d", i)), true))
	}
	now := 11000 + 7*waitingTestDayMs
	keepWaiting(t, s, now)
	if got := readWaiting(t, s, now); got.HeldCount != 0 || got.DueCount != 0 || got.LowCount != 0 || got.NextEligibleAtMs != nil {
		t.Fatalf("stats: %+v", got)
	}
	if wakes, err := s.DigestHeldWakes(t.Context(), core.DigestDueQuery{IdentityID: bindingOwnerID, NowMs: now}); err != nil || wakes {
		t.Fatalf("wakes %t %v", wakes, err)
	}
	for _, op := range []core.DigestOpportunity{core.DigestOpportunityIdle, core.DigestOpportunityTurnBoundary} {
		claim, err := s.Claim(t.Context(), core.DigestClaim{IdentityID: bindingOwnerID, Opportunity: op, Kind: core.DigestProjectionFull,
			ChecklistID: digestTestChecklist, AttemptToken: digestTestToken, NowMs: now})
		if err != nil || claim != nil {
			t.Fatalf("%s claim: %+v %v", op, claim, err)
		}
	}
	for _, id := range ids {
		var body string
		if err := s.db.QueryRowContext(t.Context(), "SELECT body FROM request_responses WHERE request_id=?", id).Scan(&body); err != nil || body == "" {
			t.Fatalf("%s: %q %v", id, body, err)
		}
	}
}

// The limit counts from the reply's own arrival, for a passenger, for a typed
// prompt and for the quiet answer to a low message.
func TestDigestQuietReplyLimit(t *testing.T) {
	parallelStorageFixture(t)
	const plain, low = core.RequestID("req_0b7f7d1c-52a5-4c56-8a5c-5bb1f2d6c101"), core.RequestID("req_0b7f7d1c-52a5-4c56-8a5c-5bb1f2d6c102")
	for _, tc := range []struct {
		name string
		at   uint64
		want []core.RequestID
	}{
		{"at the limit", 11000 + waitingTestDayMs, []core.RequestID{plain, low}},
		{"past the limit", 11000 + waitingTestDayMs + 1, []core.RequestID{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, svc, _ := waitingFixture(t)
			seedReply(t, svc, plain, true)
			seedLowReply(t, svc, low, true)
			keepWaiting(t, s, tc.at)
			if got := readWaiting(t, s, tc.at); (got.HeldCount == 1) != (len(tc.want) != 0) {
				t.Fatalf("stats: %+v", got)
			}
			if got := claimable(t, s, core.DigestOpportunityTurnBoundary, true, tc.at); !slices.Equal(got, tc.want) {
				t.Fatalf("typed prompt: %v", got)
			}
			if got := claimable(t, s, core.DigestOpportunityIdle, false, tc.at); !slices.Equal(got, tc.want) {
				t.Fatalf("idle: %v", got)
			}
		})
	}
}

// Announcements, ordinary replies and requests that still accept an answer arrive
// however old they are. An old quiet reply does not travel with them.
func TestDigestOldWorkStillArrives(t *testing.T) {
	parallelStorageFixture(t)
	s, svc, _ := waitingFixture(t)
	request, _ := seedDigestRequest(t, s, 1, false)
	reply := seedReply(t, svc, noticeTestID, false)
	seedReply(t, svc, "req_0b7f7d1c-52a5-4c56-8a5c-5bb1f2d6c101", true)
	in := optIntoRequestHold(holdRequest())
	in.RequestID, in.AttemptID, in.Kind, in.Wait = "req_5d2c8f1e-3f8a-4d1e-9f43-0c6a7d1b2e55", "a_announcement", core.RequestKindAnnouncement, false
	in.DeliveryPolicy.Priority, in.DeliveryPolicy.LowMaxWaitMs = "low", waitingTestLowMs
	if _, err := svc.Enqueue(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	now := 11000 + 6*waitingTestDayMs
	keepWaiting(t, s, now)
	want := []core.RequestID{request, reply, in.RequestID}
	if got := readWaiting(t, s, now); got.HeldCount != 3 {
		t.Fatalf("stats: %+v", got)
	}
	for _, op := range []core.DigestOpportunity{core.DigestOpportunityIdle, core.DigestOpportunityTurnBoundary} {
		if got := claimable(t, s, op, false, now); !slices.Equal(got, want) {
			t.Fatalf("%s: %v", op, got)
		}
	}
}

// A quiet reply in a delivery that no prompt confirmed is offered again only
// within its limit.
func TestDigestMissedQuietReplyLimit(t *testing.T) {
	parallelStorageFixture(t)
	for _, tc := range []struct {
		name string
		at   uint64
		want int
	}{{"at the limit", 11000 + waitingTestDayMs, 1}, {"past the limit", 11000 + waitingTestDayMs + 1, 0}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			s, svc, _ := waitingFixture(t)
			seedLowReply(t, svc, noticeTestID, true)
			const sent = 11000 + waitingTestLowMs
			claim, err := s.Claim(ctx, core.DigestClaim{IdentityID: bindingOwnerID, Opportunity: core.DigestOpportunityIdle, Kind: core.DigestProjectionFull,
				ChecklistID: digestTestChecklist, AttemptToken: digestTestToken, NowMs: sent})
			if err != nil || claim == nil {
				t.Fatalf("claim: %+v %v", claim, err)
			}
			if ok, err := s.SettleDigestWakeLine(ctx, core.DigestSettlement{IdentityID: bindingOwnerID, ChecklistID: claim.ID, AttemptToken: claim.AttemptToken,
				Outcome: core.DigestStateDelivered, NowMs: sent}); err != nil || !ok {
				t.Fatalf("settle: %t %v", ok, err)
			}
			keepWaiting(t, s, tc.at)
			if got := claimable(t, s, core.DigestOpportunityTurnBoundary, false, tc.at); len(got) != tc.want {
				t.Fatalf("offered again: %v", got)
			}
			again, err := s.Claim(ctx, core.DigestClaim{IdentityID: bindingOwnerID, Opportunity: core.DigestOpportunityTurnBoundary, Kind: core.DigestProjectionFull,
				ChecklistID: "9e0dfb2b-5f0c-4b5c-b5c8-1a0f5f4c3b21", AttemptToken: digestTestNextToken, NowMs: tc.at})
			if err != nil || (again != nil) != (tc.want == 1) {
				t.Fatalf("claim: %+v %v", again, err)
			}
		})
	}
}
