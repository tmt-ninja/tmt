package storage

import (
	"fmt"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// directNoticeFixture is the managed Codex seat with a request it sent itself,
// whose result or timeout is claimed for an immediate notice.
func directNoticeFixture(t *testing.T, priority string, kind core.HintKind) (*codexHandoffFixture, *RequestService, core.DirectNotice) {
	t.Helper()
	f := newCodexHandoffFixture(t)
	if _, err := f.store.db.ExecContext(t.Context(), "DELETE FROM focus_items"); err != nil {
		t.Fatal(err)
	}
	clock := &requestClock{ms: 12_000}
	service := NewRequestService(f.store, clock)
	in := inboxRequest("req_020b1600-4d94-4f36-91e0-000000000077")
	seat, member := bindingOwnerID, bindingOtherID
	in.Originator.IdentityID, in.Recipient, in.Route.Recipient = &seat, &member, &member
	in.Wait, in.ExpiresAtMs = false, 900_000
	in.DeliveryPolicy = &core.RequestDeliveryPolicy{Kind: core.DigestKindFyi, Mode: core.RequestDeliveryRequest, Automatic: true, Priority: priority}
	prepared, err := service.EnqueueWithNotifications(t.Context(), in, core.NotificationPolicy{DeadlineMs: 12_500, TimeoutMs: 500})
	if err != nil {
		t.Fatal(err)
	}
	clock.ms = 13_000
	var hint *core.OriginatorHint
	if kind == core.HintReply {
		_, hint, err = service.SubmitResponseWithHint(t.Context(), core.SubmitResponse{RequestID: in.RequestID, Receipt: prepared.Receipt, Body: "done"}, nil)
	} else {
		hint, err = service.ClaimTimeoutHint(t.Context(), in.RequestID)
	}
	if err != nil || hint == nil {
		t.Fatalf("claimed hint = %+v, %v", hint, err)
	}
	return f, service, core.DirectNotice{RecipientID: seat, RequestID: in.RequestID, Hint: hint}
}

func claimDirect(t *testing.T, store *Storage, opportunity core.DigestOpportunity, now uint64) int {
	t.Helper()
	batch, err := store.Claim(t.Context(), core.DigestClaim{IdentityID: bindingOwnerID, ChecklistID: "0f6f2b54-6a3f-4f0e-8f5e-0d8b3a3a9d11",
		AttemptToken: "7a1a6a4c-1a43-4b59-9a0b-6a8a2f9d1c22", Kind: core.DigestProjectionFull, Opportunity: opportunity, NowMs: now})
	if err != nil {
		t.Fatal(err)
	}
	if batch == nil {
		return 0
	}
	var items int
	if err := store.db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM focus_items WHERE checklist_id=?", batch.ID).Scan(&items); err != nil {
		t.Fatal(err)
	}
	return items
}

func TestDirectNoticeWaitsForWorkingHook(t *testing.T) {
	f, service, notice := directNoticeFixture(t, "normal", core.HintReply)
	if held, err := service.HoldDirectNotice(t.Context(), notice); err != nil || held {
		t.Fatalf("a seat whose hooks never reported held its notice: %t, %v", held, err)
	}
	if n := f.count(t, "SELECT (SELECT COUNT(*) FROM focus_items)+(SELECT COUNT(*) FROM digest_counters WHERE due_through_sequence>0)"); n != 0 {
		t.Fatalf("refused hold wrote %d rows", n)
	}
	state, err := service.ReadNotification(t.Context(), notice.RequestID)
	if err != nil || state.Reply != core.WakeClaimed {
		t.Fatalf("the caller lost its claim: %+v, %v", state, err)
	}
}

func TestDirectNoticeIsDueAtTheNextOpportunity(t *testing.T) {
	const ownerPolicy = `INSERT INTO focus_policies(identity_id,owner_identity_id,setter_identity_id,revision,until_ms)
		VALUES('` + string(bindingOwnerID) + `','` + string(bindingOtherID) + `','` + string(bindingOtherID) + `',1,9000000)`
	for _, tc := range []struct {
		name, priority, policy string
		kind                   core.HintKind
		opportunity            core.DigestOpportunity
	}{
		{"result at idle", "normal", "", core.HintReply, core.DigestOpportunityIdle},
		{"result at turn end", "normal", "", core.HintReply, core.DigestOpportunityTurnBoundary},
		{"timeout at idle", "normal", "", core.HintTimeout, core.DigestOpportunityIdle},
		{"legacy request", "", "", core.HintReply, core.DigestOpportunityIdle},
		{"policy owner at idle", "normal", ownerPolicy, core.HintReply, core.DigestOpportunityIdle},
		{"policy owner at turn end", "normal", ownerPolicy, core.HintReply, core.DigestOpportunityTurnBoundary},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, service, notice := directNoticeFixture(t, tc.priority, tc.kind)
			f.prompt(t, "turn-a", "private", 13_100)
			f.stop(t, "turn-a", "final", 13_200)
			if tc.policy != "" {
				if _, err := f.store.db.ExecContext(t.Context(), tc.policy); err != nil {
					t.Fatal(err)
				}
			}
			if held, err := service.HoldDirectNotice(t.Context(), notice); err != nil || !held {
				t.Fatalf("hold = %t, %v", held, err)
			}
			// The claim is spent, so nothing can type the notice as well.
			if held, err := service.HoldDirectNotice(t.Context(), notice); err != nil || held {
				t.Fatalf("second hold = %t, %v", held, err)
			}
			if n := claimDirect(t, f.store, tc.opportunity, 13_500); n != 1 {
				t.Fatalf("claimed %d items, want the notice", n)
			}
		})
	}
}

func TestNoReplyMessageIsHeldOrTypedOnce(t *testing.T) {
	for _, hooks := range []bool{true, false} {
		t.Run(fmt.Sprintf("hooks %t", hooks), func(t *testing.T) {
			f := newCodexHandoffFixture(t)
			ctx := t.Context()
			if _, err := f.store.db.ExecContext(ctx, "DELETE FROM focus_items"); err != nil {
				t.Fatal(err)
			}
			if hooks {
				f.prompt(t, "turn-a", "private", 12_100)
				f.stop(t, "turn-a", "final", 12_200)
			}
			service := NewRequestService(f.store, &requestClock{ms: 13_000})
			in := optIntoRequestHold(holdRequest())
			in.Kind, in.Wait, in.ExpiresAtMs = core.RequestKindAnnouncement, false, 900_000
			in.DeliveryPolicy.Priority = "normal"
			prepared, err := service.Enqueue(ctx, in)
			if err != nil {
				t.Fatal(err)
			}
			held, err := service.HoldDirectNotice(ctx, core.DirectNotice{RecipientID: bindingOwnerID, RequestID: in.RequestID})
			if err != nil || held != hooks {
				t.Fatalf("hooks %t: held = %t, %v", hooks, held, err)
			}
			if prepared.Receipt != "" {
				t.Fatalf("an announcement has receipt %q", prepared.Receipt)
			}
			if hooks {
				if n := claimDirect(t, f.store, core.DigestOpportunityIdle, 13_500); n != 1 {
					t.Fatalf("claimed %d items, want the message", n)
				}
				return
			}
			query := core.ReleasedWakeQuery{RequestID: in.RequestID, RecipientID: bindingOwnerID}
			if claim, err := service.ClaimReleasedWake(ctx, query); err != nil || claim.Claimed {
				t.Fatalf("an ordinary wake claimed an announcement: %+v, %v", claim, err)
			}
			query.NoReply = true
			claim, err := service.ClaimReleasedWake(ctx, query)
			if err != nil || !claim.Claimed {
				t.Fatalf("typed claim = %+v, %v", claim, err)
			}
			proof := core.ReleasedWakeProof{RequestID: in.RequestID, RecipientID: bindingOwnerID, Generation: *claim.Generation}
			if payload, err := service.ReadClaimedWake(ctx, proof); err != nil || payload == nil || payload.Message != in.Message {
				t.Fatalf("payload = %+v, %v", payload, err)
			}
			if err := service.SettleReleasedWake(ctx, core.ReleasedWakeSettlement{Proof: proof, Outcome: core.WakeSent}); err != nil {
				t.Fatal(err)
			}
			if claim, err := service.ClaimReleasedWake(ctx, query); err != nil || claim.Claimed {
				t.Fatalf("the message can be typed twice: %+v, %v", claim, err)
			}
		})
	}
}

func TestQuestionFollowsOneTurn(t *testing.T) {
	f, service, notice := directNoticeFixture(t, "normal", core.HintReply)
	f.prompt(t, "turn-a", "private", 13100)
	if _, err := f.store.db.ExecContext(t.Context(), `UPDATE identity_session_preferences SET driver_state=json_set(driver_state,'$.activity.state','waiting') WHERE identity_id=?`, bindingOwnerID); err != nil {
		t.Fatal(err)
	}
	assertWaiting := func(want bool) {
		t.Helper()
		input, err := f.store.MemberQuestion(t.Context(), bindingOwnerID)
		got := input.Question
		if err != nil || got != want {
			t.Fatalf("waiting=%v err=%v", got, err)
		}
	}
	assertWaiting(true)
	held, err := service.HoldDirectNotice(t.Context(), notice)
	if !held || err != nil {
		t.Fatal(held, err)
	}
	if n := claimDirect(t, f.store, core.DigestOpportunityIdle, 13500); n != 0 {
		t.Fatal(n)
	}
	f.stop(t, "turn-a", "final", 13600)
	assertWaiting(false)
	if n := claimDirect(t, f.store, core.DigestOpportunityIdle, 13700); n != 1 {
		t.Fatal(n)
	}
}

func TestMemberQuestionBeforePasteKeepsTheClaimOnce(t *testing.T) {
	f := newCodexHandoffFixture(t)
	ctx := t.Context()
	if _, err := f.store.db.ExecContext(ctx, "DELETE FROM focus_items"); err != nil {
		t.Fatal(err)
	}
	f.prompt(t, "turn-a", "private", 12100)
	s := NewRequestService(f.store, &requestClock{ms: 13000})
	in := optIntoRequestHold(holdRequest())
	in.Wait, in.ExpiresAtMs = false, 900000
	in.DeliveryPolicy.Priority = "normal"
	if _, err := s.Enqueue(ctx, in); err != nil {
		t.Fatal(err)
	}
	proof := requireClaim(t, s, core.ReleasedWakeQuery{RequestID: in.RequestID, RecipientID: bindingOwnerID})
	// A question seen just before paste may have ended by settlement.
	f.stop(t, "turn-a", "final", 12900)
	settlement := core.ReleasedWakeSettlement{Proof: proof, Outcome: core.WakeQuestion}
	if err := s.SettleReleasedWake(ctx, settlement); err != nil {
		t.Fatal(err)
	}
	if err := s.SettleReleasedWake(ctx, settlement); err == nil {
		t.Fatal("spent claim reused")
	}
	if n := claimDirect(t, f.store, core.DigestOpportunityIdle, 13500); n != 1 {
		t.Fatal(n)
	}
}

func TestMemberQuestionBelongsToTheCurrentSession(t *testing.T) {
	store := bindingFixture(t)
	seedAdvisoryWakeActivity(t, store, "waiting")
	check := func(want bool) {
		t.Helper()
		input, err := store.MemberQuestion(t.Context(), bindingOwnerID)
		waiting := input.Question
		if err != nil || waiting != want {
			t.Fatal(waiting, err)
		}
	}
	check(true)
	editResumeFixture(t, store, "UPDATE bindings SET runtime_start_identity='replacement' WHERE id=?", bindingID1)
	check(false)
	editResumeFixture(t, store, "UPDATE bindings SET runtime_start_identity='runtime-start',observed_provider_session_id='next-session' WHERE id=?", bindingID1)
	check(false)
}

func TestQuestionAfterPreparationPreventsWake(t *testing.T) {
	store := bindingFixture(t)
	seedAdvisoryWakeActivity(t, store, "working")
	service := NewRequestService(store, &requestClock{ms: 10000})
	in := optIntoRequestHold(holdRequest())
	in.Wait, in.ExpiresAtMs = false, 900000
	prepared, err := service.Enqueue(t.Context(), in)
	if err != nil || prepared.MemberQuestion {
		t.Fatal(prepared, err)
	}
	editResumeFixture(t, store, `UPDATE identity_session_preferences SET driver_state=json_set(driver_state,'$.activity.state','waiting') WHERE identity_id=?`, bindingOwnerID)
	claim, err := service.ClaimReleasedWake(t.Context(), core.ReleasedWakeQuery{RequestID: in.RequestID, RecipientID: bindingOwnerID})
	if err != nil || !claim.MemberQuestion || claim.Claimed {
		t.Fatal(claim, err)
	}
	assertAdvisoryWakeState(t, store, in.RequestID, core.WakeNotAttempted, new("pending"))
	if n := claimDirect(t, store, core.DigestOpportunityIdle, 10500); n != 0 {
		t.Fatal(n)
	}
	editResumeFixture(t, store, `UPDATE identity_session_preferences SET driver_state=json_set(driver_state,'$.activity.state','idle') WHERE identity_id=?`, bindingOwnerID)
	if n := claimDirect(t, store, core.DigestOpportunityIdle, 11000); n != 1 {
		t.Fatal(n)
	}
}

func TestMemberQuestionKeepsAnUnsentNotice(t *testing.T) {
	f, service, notice := directNoticeFixture(t, "normal", core.HintReply)
	f.prompt(t, "turn-a", "private", 13100)
	if err := service.SettleHint(t.Context(), *notice.Hint, core.WakeQuestion); err != nil {
		t.Fatal(err)
	}
	checkReplyNotice(t, service, notice.RequestID, core.WakeUnavailable)
	f.stop(t, "turn-a", "final", 13200)
	if n := claimDirect(t, f.store, core.DigestOpportunityIdle, 13500); n != 1 {
		t.Fatal(n)
	}
}

func TestMemberQuestionKeepsAnUnsentBatch(t *testing.T) {
	t.Run("registered", func(t *testing.T) { heldReplyBatch(t, true) })
	t.Run("joined", func(t *testing.T) { heldReplyBatch(t, false) })
}
func heldReplyBatch(t *testing.T, registered bool) {
	store := bindingFixture(t)
	seedAdvisoryWakeActivity(t, store, "working")
	ctx := t.Context()
	service := NewRequestService(store, &requestClock{ms: 10000})
	_, batch := queueTestReply(t, service, "one", bindingOwnerID, bindingOtherID, 50)
	_, second := queueTestReply(t, service, "two", bindingOwnerID, bindingOtherID, 50)
	if batch.ID != second.ID {
		t.Fatal("split batch")
	}
	worker := core.ProcessIncarnation{PID: 500, StartIdentity: "worker"}
	electTestReplyWorker(t, service, batch, worker)
	if claim, err := service.ClaimReplyNoticeSend(ctx, batch.ID, worker); err != nil || claim.Kind != core.ReplyNoticeReady {
		t.Fatal(claim, err)
	}
	if registered {
		for _, id := range []core.RequestID{"one", "two"} {
			if admission, err := service.AdmitReplyNoticeFrame(ctx, batch.ID, worker, id); err != nil || admission != core.ReplyNoticeAdmitted {
				t.Fatal(admission, err)
			}
			if err := service.SettleReplyNoticeFrame(ctx, batch.ID, worker, id, core.WakeQuestion); err != nil {
				t.Fatal(err)
			}
		}
		if err := service.FinishReplyNoticeBatch(ctx, batch.ID, worker); err != nil {
			t.Fatal(err)
		}
	} else {
		if admission, err := service.AdmitReplyNoticeFallback(ctx, batch.ID, worker); err != nil || admission != core.ReplyNoticeAdmitted {
			t.Fatal(admission, err)
		}
		if err := service.SettleReplyNoticeBatch(ctx, batch.ID, worker, core.WakeQuestion); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []core.RequestID{"one", "two"} {
		checkReplyNotice(t, service, id, core.WakeUnavailable)
	}
	editResumeFixture(t, store, `UPDATE identity_session_preferences SET driver_state=json_set(driver_state,'$.activity.state','idle') WHERE identity_id=?`, bindingOwnerID)
	if n := claimDirect(t, store, core.DigestOpportunityIdle, 13500); n != 2 {
		t.Fatal(n)
	}
}

func TestMemberQuestionOfHeadlessRunner(t *testing.T) {
	store := bindingFixture(t)
	builtin := reservationFixture(bindingID1, bindingOwnerID, "member-1")
	builtin.Target.Server.Host = core.BuiltinHost
	b := publishBindingFixture(t, store, builtin)
	editResumeFixture(t, store, `UPDATE bindings SET runtime_state='running',last_transition='started',runtime_pid=120,runtime_start_identity='runtime-start',launch_owner_pid=119,launch_owner_start_identity='owner-start' WHERE id=?`, b.ID)
	editResumeFixture(t, store, `INSERT INTO identity_metadata(identity_id,key,value) VALUES (?1,?2,'true'),(?1,?3,'waiting')`, bindingOwnerID, core.MemberHeadlessKey, core.MemberQuestionKey)
	s := NewRequestService(store, &requestClock{ms: 10000})
	in := optIntoRequestHold(holdRequest())
	in.Wait, in.ExpiresAtMs = false, 900000
	prepared, err := s.Enqueue(t.Context(), in)
	if err != nil || !prepared.MemberQuestion {
		t.Fatal(prepared, err)
	}
	if n := claimDirect(t, store, core.DigestOpportunityIdle, 11000); n != 0 {
		t.Fatal(n)
	}
	editResumeFixture(t, store, "UPDATE identity_metadata SET value='lost' WHERE identity_id=? AND key=?", bindingOwnerID, core.MemberQuestionKey)
	if n := claimDirect(t, store, core.DigestOpportunityIdle, 12000); n != 1 {
		t.Fatal(n)
	}
}

func TestMemberInputLineBelongsToOneRun(t *testing.T) {
	ctx := t.Context()
	for _, driver := range []core.DriverName{core.DriverClaude, core.DriverCodex} {
		store := resumedDigestMember(t, driver)
		read := func(want bool) ports.MemberInput {
			t.Helper()
			input, err := store.MemberQuestion(ctx, bindingOwnerID)
			if err != nil || input.Driver != driver || input.Question || (input.RememberEmpty != nil) != want {
				t.Fatalf("%s wants input line %t, got %+v, %v", driver, want, input, err)
			}
			return input
		}
		first := read(true)
		if err := first.RememberEmpty(ctx); err != nil {
			t.Fatal(err)
		}
		read(false)
		if err := store.Read(ctx, func(tx ports.StoreTx) error {
			m, err := tx.Identities().ReadMetadata(bindingOwnerID)
			if _, ok := m[inputLineKey]; ok {
				t.Fatal("input line in user metadata")
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		editResumeFixture(t, store, "UPDATE bindings SET runtime_start_identity='new-run'")
		read(true)
		if first.RememberEmpty(ctx) == nil {
			t.Fatal("old run recorded a line")
		}
		read(true)
		editResumeFixture(t, store, "UPDATE identity_session_preferences SET resume_pending_at_ms=NULL")
		read(false)
	}
}
