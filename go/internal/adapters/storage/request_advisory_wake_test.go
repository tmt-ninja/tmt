package storage

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func seedAdvisoryWakeActivity(t *testing.T, store *Storage, phase string) {
	t.Helper()
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	editResumeFixture(t, store, `UPDATE bindings SET runtime_state='running',last_transition='started',
		runtime_pid=120,runtime_start_identity='runtime-start',observed_provider_session_id='captured-session',
		launch_owner_pid=119,launch_owner_start_identity='owner-start' WHERE id=?`, binding.ID)
	editResumeFixture(t, store, `INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,
		runtime_mode,provider_session_id,driver_state,driver_state_version)
		VALUES (?1,'claude','claude','default','captured-session',
			json_object('activity',json_object('session','captured-session','pid',120,'start','runtime-start',
			'turn','test-turn','state',?2,'sinceMs',9000,'lastActivityMs',9000)),3)`, bindingOwnerID, phase)
}

func assertAdvisoryWakeState(t *testing.T, store *Storage, id core.RequestID, state core.WakeState, capture *string) {
	t.Helper()
	var wake core.WakeState
	var attempt core.AttemptStatus
	var acknowledged uint64
	var actual *string
	err := store.db.QueryRowContext(t.Context(), `SELECT wake_state,status,recipient_attention_acknowledged_revision,
		(SELECT delivery FROM capture_entries WHERE request_id=?1 AND kind='input')
		FROM request_attempts WHERE request_id=?1`, id).Scan(&wake, &attempt, &acknowledged, &actual)
	if err != nil || wake != state || attempt != core.AttemptQueued || acknowledged != 0 || !equalOptionalText(capture, actual) {
		t.Fatalf("advisory state wake=%q attempt=%q acknowledged=%d capture=%v, %v", wake, attempt, acknowledged, actual, err)
	}
}

func TestAdvisoryWakeLeavesAttemptUnreadAndUsesNativeWorkingCapture(t *testing.T) {
	for _, phase := range []string{"idle", "working"} {
		t.Run(phase, func(t *testing.T) {
			parallelStorageFixture(t)
			store := bindingFixture(t)
			seedAdvisoryWakeActivity(t, store, phase)
			ctx := t.Context()
			service := NewRequestService(store, &requestClock{ms: 10000})
			input := holdRequest()
			if _, err := service.Enqueue(ctx, input); err != nil {
				t.Fatal(err)
			}
			claim, err := service.ClaimAdvisoryWake(ctx, input.RequestID, bindingOwnerID)
			if err != nil || claim.State != core.WakeClaimed || claim.Proof == nil {
				t.Fatalf("advisory claim = %+v, %v", claim, err)
			}
			var capture *string
			if phase == "working" {
				pending := "pending"
				capture = &pending
			}
			assertAdvisoryWakeState(t, store, input.RequestID, core.WakeClaimed, capture)

			before := roomFixtureCursor(t, store)
			eligible, err := service.AdvisoryWakeEligible(ctx, *claim.Proof)
			if err != nil || !eligible || roomFixtureCursor(t, store) != before {
				t.Fatalf("eligibility wrote or refused the active request: %t, %v", eligible, err)
			}
			stale := *claim.Proof
			stale.Generation[0] ^= 1
			requireRequestFailure(t, service.SettleAdvisoryWake(ctx, stale, core.WakeSent), "REQUEST_STATE_ERROR", 1)
			if roomFixtureCursor(t, store) != before {
				t.Fatal("stale claim wrote state")
			}
			if err := service.SettleAdvisoryWake(ctx, *claim.Proof, core.WakeSent); err != nil {
				t.Fatal(err)
			}
			if phase == "working" {
				delivered := "delivered"
				capture = &delivered
			}
			assertAdvisoryWakeState(t, store, input.RequestID, core.WakeSent, capture)
			unread, err := service.ListX(ctx, core.XQuery{Identity: bindingOwnerID, Direction: core.XIncoming})
			if err != nil || len(unread.Items) != 1 || unread.Items[0].RequestID != input.RequestID {
				t.Fatalf("advisory settlement lost queued attention: %+v, %v", unread, err)
			}
		})
	}
}

func TestAdvisoryWakeRefusesReplayAfterUnknownAndSkipsPassthrough(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	seedAdvisoryWakeActivity(t, store, "working")
	ctx := t.Context()
	service := NewRequestService(store, &requestClock{ms: 10000})
	input := holdRequest()
	if _, err := service.Enqueue(ctx, input); err != nil {
		t.Fatal(err)
	}
	first, err := service.ClaimAdvisoryWake(ctx, input.RequestID, bindingOwnerID)
	if err != nil || first.Proof == nil {
		t.Fatalf("original claim = %+v, %v", first, err)
	}
	otherService := NewRequestService(store, &requestClock{ms: 10000})
	before := roomFixtureCursor(t, store)
	retained, err := otherService.ClaimAdvisoryWake(ctx, input.RequestID, bindingOwnerID)
	if err != nil || retained.State != core.WakeClaimed || retained.Proof != nil || roomFixtureCursor(t, store) != before {
		t.Fatalf("lost invocation granted a second wake: %+v, %v", retained, err)
	}
	requireRequestFailure(t, otherService.SettleAdvisoryWake(ctx, *first.Proof, core.WakeSent), "REQUEST_STATE_ERROR", 1)
	if err := service.SettleAdvisoryWake(ctx, *first.Proof, core.WakeUncertain); err != nil {
		t.Fatal(err)
	}
	uncertain := "uncertain"
	assertAdvisoryWakeState(t, store, input.RequestID, core.WakeUncertain, &uncertain)
	before = roomFixtureCursor(t, store)
	retained, err = otherService.ClaimAdvisoryWake(ctx, input.RequestID, bindingOwnerID)
	if err != nil || retained.State != core.WakeUncertain || retained.Proof != nil || roomFixtureCursor(t, store) != before {
		t.Fatalf("unknown delivery was replayable: %+v, %v", retained, err)
	}

	passthrough := input
	passthrough.RequestID, passthrough.AttemptID = sendNowOther, "passthrough-attempt"
	passthrough.Wait = false
	passthrough.DeliveryPolicy = &core.RequestDeliveryPolicy{Kind: core.DigestKindFyi, Mode: core.RequestDeliveryPassthrough, Automatic: true}
	editResumeFixture(t, store, "INSERT INTO identity_metadata VALUES (?,'user','true')", *passthrough.Originator.IdentityID)
	if _, err := service.Enqueue(ctx, passthrough); err != nil {
		t.Fatal(err)
	}
	before = roomFixtureCursor(t, store)
	skipped, err := service.ClaimAdvisoryWake(ctx, passthrough.RequestID, bindingOwnerID)
	if err != nil || skipped.State != core.WakeNotAttempted || skipped.Proof != nil || roomFixtureCursor(t, store) != before {
		t.Fatalf("advisory wake started passthrough delivery: %+v, %v", skipped, err)
	}
	assertAdvisoryWakeState(t, store, passthrough.RequestID, core.WakeNotAttempted, nil)
}

func TestAdvisoryWakeRechecksHeldAndChangedRoom(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	heldStore := holdStorageFixture(t)
	heldService := NewRequestService(heldStore, &requestClock{ms: 10000})
	input := holdRequest()
	if _, err := heldService.Enqueue(ctx, input); err != nil {
		t.Fatal(err)
	}
	held, err := heldService.ClaimAdvisoryWake(ctx, input.RequestID, bindingOwnerID)
	if err != nil || held.State != core.WakeNotAttempted || held.Proof != nil {
		t.Fatalf("Digest hold was woken: %+v, %v", held, err)
	}
	assertAdvisoryWakeState(t, heldStore, input.RequestID, core.WakeNotAttempted, nil)

	store := bindingFixture(t)
	seedAdvisoryWakeActivity(t, store, "working")
	room := putRoomFixture(t, store, testRoomID, core.RoomWrite{Name: "Advisory Room",
		MemberIDs: []core.IdentityID{bindingOwnerID, bindingOtherID}})
	input.RoomID = &room.ID
	service := NewRequestService(store, &requestClock{ms: 10000})
	if _, err := service.Enqueue(ctx, input); err != nil {
		t.Fatal(err)
	}
	claim, err := service.ClaimAdvisoryWake(ctx, input.RequestID, bindingOwnerID)
	if err != nil || claim.Proof == nil {
		t.Fatalf("Room claim = %+v, %v", claim, err)
	}
	putRoomFixture(t, store, testRoomID, core.RoomWrite{Name: room.Name, ExpectedRevision: room.Revision,
		MemberIDs: []core.IdentityID{bindingOtherID}})
	before := roomFixtureCursor(t, store)
	eligible, err := service.AdvisoryWakeEligible(ctx, *claim.Proof)
	if err != nil || eligible || roomFixtureCursor(t, store) != before {
		t.Fatalf("drifted membership was eligible or changed state: %t, %v", eligible, err)
	}
	if err := service.SettleAdvisoryWake(ctx, *claim.Proof, core.WakeUnavailable); err != nil {
		t.Fatal(err)
	}
	assertAdvisoryWakeState(t, store, input.RequestID, core.WakeUnavailable, nil)
}
