package storage

import (
	"fmt"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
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
