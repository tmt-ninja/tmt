package storage

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const holdPolicyOwner core.IdentityID = "757d5538-4d65-4239-88b8-bd2ec5e1ee2b"
const holdRequestID core.RequestID = "req_05b6cc7a-e63c-4b23-94d2-d78db328128c"

func holdRequest() core.PrepareRequest {
	in := inboxRequest(holdRequestID)
	sender, recipient := bindingOtherID, bindingOwnerID
	in.Originator.IdentityID, in.Recipient, in.Route.Recipient = &sender, &recipient, &recipient
	return in
}

func optIntoRequestHold(in core.PrepareRequest) core.PrepareRequest {
	in.DeliveryPolicy = &core.RequestDeliveryPolicy{Kind: core.DigestKindReview, Mode: core.RequestDeliveryRequest, Automatic: true}
	return in
}

func holdStorageFixture(t *testing.T) *Storage {
	t.Helper()
	store := bindingFixture(t)
	ctx := t.Context()
	if err := store.transact(ctx, false, func(r records) error {
		return r.Identities().Insert(core.Identity{ID: holdPolicyOwner, Name: "Lead", CanonicalName: "lead", Lifetime: core.LifetimeSaved}, 9000)
	}); err != nil {
		t.Fatal(err)
	}
	view, err := store.WritePolicy(ctx, core.DigestPolicyWrite{IdentityID: bindingOwnerID, OwnerID: holdPolicyOwner, SetterID: holdPolicyOwner,
		NowMs: 9000, UntilMs: 30000})
	if err != nil || view.Policy == nil {
		t.Fatalf("lease: %+v %v", view, err)
	}
	if _, err := store.SyncReceiving(ctx, core.DigestReceivingWrite{Enabled: true, Default: core.OrchReceiving{Mode: core.OrchReceivingAuto}}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, "INSERT INTO orchestration_focus(identity_id,revision,start_ms,end_ms) VALUES (?,1,9500,20000)", bindingOwnerID); err != nil {
		t.Fatal(err)
	}
	return store
}

func setLowTestPolicy(t *testing.T, store *Storage, until uint64) {
	t.Helper()
	if _, err := store.WritePolicy(t.Context(), core.DigestPolicyWrite{IdentityID: bindingOwnerID, OwnerID: bindingOtherID,
		SetterID: bindingOtherID, NowMs: 9000, UntilMs: until}); err != nil {
		t.Fatal(err)
	}
}

func TestDigestScheduledLowWakeDeadline(t *testing.T) {
	for _, path := range []string{"no policy", "expired", "advisory", "released", "checklist"} {
		t.Run(path, func(t *testing.T) {
			parallelStorageFixture(t)
			ctx := t.Context()
			store := bindingFixture(t)
			seedAdvisoryWakeActivity(t, store, "idle")
			switch path {
			case "no policy":
			case "expired":
				setLowTestPolicy(t, store, 60001)
			default:
				setLowTestPolicy(t, store, 200000)
			}
			if path == "released" {
				if _, err := store.SyncReceiving(ctx, core.DigestReceivingWrite{Enabled: true, Default: core.OrchReceiving{Mode: core.OrchReceivingDirect}}); err != nil {
					t.Fatal(err)
				}
			}
			job := jobDefinitionFixture("Check the queue")
			job.Priority, job.LowMaxWaitMs = "low", new(uint64(31000))
			stored := jobRunFixture(t, store, job)
			clock := &requestClock{ms: 60001}
			svc := NewRequestService(store, clock)
			run, err := svc.RunJob(ctx, core.OrchJobRunInput{JobID: stored.ID, Revision: stored.Revision, SlotMs: 60000,
				Originator: core.Originator{Kind: core.OriginatorUnknown}, RetentionDays: 1})
			if err != nil || run.Acceptance == nil || len(run.Acceptance.Receipt.Items) != 1 {
				t.Fatalf("scheduled dispatch: %+v %v", run, err)
			}
			id := run.Acceptance.Receipt.Items[0].RequestID
			if path == "no policy" || path == "expired" {
				// The initial advisory offer is the only one. No tick or retry.
				claim, err := svc.ClaimAdvisoryWake(ctx, id, bindingOwnerID)
				if err != nil || claim.Proof == nil || claim.State != core.WakeClaimed {
					t.Fatalf("immediate advisory: %+v %v", claim, err)
				}
				if err := svc.SettleAdvisoryWake(ctx, *claim.Proof, core.WakeSent); err != nil {
					t.Fatal(err)
				}
				assertAdvisoryWakeState(t, store, id, core.WakeSent, new("delivered"))
				if len(snapshotRequestTestTable(t, store.db, "focus_items")) != 0 {
					t.Fatal("unheld job left a Digest item")
				}
				return
			}
			query := core.ReleasedWakeQuery{RequestID: id, RecipientID: bindingOwnerID}
			const deadline = 91001
			for _, at := range []int64{60001, deadline - 1} {
				clock.ms = at
				if claim, err := svc.ClaimAdvisoryWake(ctx, id, bindingOwnerID); err != nil || claim.Proof != nil || claim.State != core.WakeNotAttempted {
					t.Fatalf("early advisory at %d: %+v %v", at, claim, err)
				}
				if claim, err := svc.ClaimReleasedWake(ctx, query); err != nil || claim.Claimed || claim.Generation != nil || claim.DigestUntilMs == nil || *claim.DigestUntilMs != deadline {
					t.Fatalf("early released at %d: %+v %v", at, claim, err)
				}
				assertAdvisoryWakeState(t, store, id, core.WakeNotAttempted, new("pending"))
			}
			clock.ms = deadline
			due := core.DigestDueQuery{IdentityID: bindingOwnerID, NowMs: deadline}
			if wakes, err := store.DigestHeldWakes(ctx, due); err != nil || !wakes {
				t.Fatalf("deadline missed: %t %v", wakes, err)
			}
			switch path {
			case "advisory":
				if claim, err := svc.ClaimAdvisoryWake(ctx, id, bindingOwnerID); err != nil || claim.Proof == nil || claim.State != core.WakeClaimed {
					t.Fatalf("advisory deadline: %+v %v", claim, err)
				}
			case "released":
				requireClaim(t, svc, query)
			case "checklist":
				c, err := store.Claim(ctx, core.DigestClaim{IdentityID: bindingOwnerID, ChecklistID: digestTestChecklist,
					AttemptToken: digestTestToken, Kind: core.DigestProjectionFull, Opportunity: core.DigestOpportunityIdle, NowMs: deadline})
				if err != nil || c == nil {
					t.Fatalf("checklist deadline: %+v %v", c, err)
				}
				if claim, err := svc.ClaimReleasedWake(ctx, query); err != nil || claim.Claimed {
					t.Fatalf("double delivery: %+v %v", claim, err)
				}
			}
			if wakes, err := store.DigestHeldWakes(ctx, due); err != nil || wakes {
				t.Fatalf("already claimed: %t %v", wakes, err)
			}
		})
	}
}

func TestDigestLowHoldLapsesWithoutTick(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	setLowTestPolicy(t, store, 20000)
	ctx := t.Context()
	clock := &requestClock{ms: 10000}
	svc := NewRequestService(store, clock)
	in := optIntoRequestHold(holdRequest())
	in.Wait = false
	in.DeliveryPolicy.Priority, in.DeliveryPolicy.LowMaxWaitMs = "low", 60000
	if p, err := svc.Enqueue(ctx, in); err != nil || p.DigestUntilMs == nil || *p.DigestUntilMs != 70000 {
		t.Fatalf("initial hold: %+v %v", p, err)
	}
	for _, at := range []uint64{19999, 20000} {
		if ready, err := store.DigestHeldWakes(ctx, core.DigestDueQuery{IdentityID: bindingOwnerID, NowMs: at}); err != nil || ready != (at == 20000) {
			t.Fatalf("idle eligibility at %d: %t %v", at, ready, err)
		}
	}
	clock.ms = 20000
	requireClaim(t, svc, core.ReleasedWakeQuery{RequestID: in.RequestID, RecipientID: bindingOwnerID})
}

func TestDigestLowAnnouncementWithoutPolicyIsDueAtDirectHandoff(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	seedAdvisoryWakeActivity(t, store, "idle")
	ctx := t.Context()
	svc := NewRequestService(store, &requestClock{ms: 10000})
	in := optIntoRequestHold(holdRequest())
	in.Kind, in.Wait = core.RequestKindAnnouncement, false
	in.DeliveryPolicy.Priority, in.DeliveryPolicy.LowMaxWaitMs = "low", core.DefaultLowMaxWaitMs
	if p, err := svc.Enqueue(ctx, in); err != nil || p.DigestUntilMs != nil {
		t.Fatalf("unheld announcement: %+v %v", p, err)
	}
	// A working prompt hook takes direct announcements through a due-now
	// checklist, even without a policy. No tick will return to wake it.
	if ok, err := svc.HoldDirectNotice(ctx, core.DirectNotice{RecipientID: bindingOwnerID, RequestID: in.RequestID}); err != nil || !ok {
		t.Fatalf("direct notice: %t %v", ok, err)
	}
	if n := claimDirect(t, store, core.DigestOpportunityIdle, 10000); n != 1 {
		t.Fatalf("immediate announcement claim got %d items", n)
	}
}

func TestDigestLowAfterTalkResumeKeepsPreparedDeadline(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	store := bindingFixture(t)
	setLowTestPolicy(t, store, 100000)
	clock := &requestClock{ms: 10000}
	svc := NewRequestService(store, clock)
	editResumeFixture(t, store, "INSERT INTO orchestration_settings VALUES (1,9,'UTC')")
	editResumeFixture(t, store, `INSERT INTO orchestration_plans(id,name,revision,priority,enabled,schedule,fields)
		VALUES (?,'Limit',1,1,1,'{"kind":"always"}','{"talkLimit":1}')`, orchPlanID)
	editResumeFixture(t, store, `INSERT INTO orchestration_plan_targets(plan_id,position,target) VALUES (?,0,'{"kind":"all"}')`, orchPlanID)
	enqueueTalkFixture(t, svc, clock, 1, bindingOtherID, bindingOwnerID)
	in := optIntoRequestHold(holdRequest())
	in.Wait = false
	in.DeliveryPolicy.Priority, in.DeliveryPolicy.LowMaxWaitMs = "low", 60000
	p, err := svc.Enqueue(ctx, in)
	if err != nil || !p.HeldForPerson || p.DigestUntilMs != nil {
		t.Fatalf("approval gate: %+v %v", p, err)
	}
	clock.ms = 55000
	released, err := store.resumeTalks(ctx, bindingOtherID, bindingOwnerID, nil, []core.RequestID{in.RequestID}, func() uint64 { return uint64(clock.ms) })
	if err != nil || len(released) != 1 || released[0] != in.RequestID {
		t.Fatalf("release: %+v %v", released, err)
	}
	query := core.ReleasedWakeQuery{RequestID: in.RequestID, RecipientID: bindingOwnerID}
	got, err := svc.ClaimReleasedWake(ctx, query)
	if err != nil || got.Claimed || got.DigestUntilMs == nil || *got.DigestUntilMs != 70000 {
		t.Fatalf("delayed release reset the deadline: %+v %v", got, err)
	}
	clock.ms = 70000
	requireClaim(t, svc, query)
}

func TestDigestLowDeadlineRespectsFocus(t *testing.T) {
	parallelStorageFixture(t)
	s := holdStorageFixture(t)
	editResumeFixture(t, s, "UPDATE orchestration_focus SET end_ms=80000 WHERE identity_id=?", bindingOwnerID)
	editResumeFixture(t, s, "UPDATE focus_policies SET until_ms=90000 WHERE identity_id=?", bindingOwnerID)
	clock := &requestClock{ms: 10000}
	svc := NewRequestService(s, clock)
	in := optIntoRequestHold(holdRequest())
	in.DeliveryPolicy.Priority, in.DeliveryPolicy.LowMaxWaitMs = "low", 30000
	if p, err := svc.Enqueue(t.Context(), in); err != nil || p.DigestUntilMs == nil || *p.DigestUntilMs != 40000 {
		t.Fatalf("enqueue: %+v %v", p, err)
	}
	clock.ms = 40000
	query := core.ReleasedWakeQuery{RequestID: in.RequestID, RecipientID: bindingOwnerID}
	if c, err := svc.ClaimReleasedWake(t.Context(), query); err != nil || c.Claimed || c.DigestUntilMs == nil {
		t.Fatalf("focus bypassed at deadline: %+v %v", c, err)
	}
	clock.ms = 80000
	requireClaim(t, svc, query)
}

func TestDigestLowAdmissionPreservesExemptions(t *testing.T) {
	for _, which := range []string{"person sender", "person recipient", "cannot report idle", "passthrough"} {
		t.Run(which, func(t *testing.T) {
			parallelStorageFixture(t)
			store := holdStorageFixture(t)
			input := optIntoRequestHold(holdRequest())
			input.Wait, input.Kind = false, core.RequestKindAnnouncement
			input.DeliveryPolicy.Priority, input.DeliveryPolicy.LowMaxWaitMs = "low", core.DefaultLowMaxWaitMs
			switch which {
			case "person sender":
				editResumeFixture(t, store, "INSERT INTO identity_metadata VALUES (?,'user','true')", bindingOtherID)
			case "person recipient":
				editResumeFixture(t, store, "INSERT INTO identity_metadata VALUES (?,'user','true')", bindingOwnerID)
			case "cannot report idle":
				publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
			case "passthrough":
				input = passthroughFixtureInput()
				editResumeFixture(t, store, "INSERT INTO identity_metadata VALUES (?,'user','true')", bindingOtherID)
			}
			svc := NewRequestService(store, &requestClock{ms: 21000})
			prepared, err := svc.Enqueue(t.Context(), input)
			if err != nil || prepared.DigestUntilMs != nil || len(snapshotRequestTestTable(t, store.db, "focus_items")) != 0 {
				t.Fatalf("unexpected hold: %+v %v", prepared, err)
			}
		})
	}
}

func TestPrepareNilPolicyPreservesLegacyRows(t *testing.T) {
	parallelStorageFixture(t)
	modern, legacy := holdStorageFixture(t), holdStorageFixture(t)
	ctx := t.Context()
	in := holdRequest()
	before := roomFixtureCursor(t, modern)
	got, err := NewRequestService(modern, &requestClock{ms: 10000}).Prepare(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	expected := core.PreparedRequest{RequestID: in.RequestID, AttemptID: in.AttemptID,
		Receipt: core.EncodeReceipt(in.RequestID, in.AttemptID, in.Route)}
	if !reflect.DeepEqual(got, expected) {
		t.Fatalf("prepared result changed: %+v", got)
	}
	// Native request/service.rs:306–309,370–379 reserves sender attention
	// before inserting the attempt and records one flow row. Native also writes
	// a delivery policy. This legacy nil-policy case omits that write. The
	// message's place in the recipient's timeline is the fourth.
	if delta := roomFixtureCursor(t, modern) - before; delta != 4 {
		t.Fatalf("nil-policy preparation advanced cursor by %d, want 4", delta)
	}
	// Native storage/requests.rs:1186–1195,1233,1483–1491 inserts the
	// first counter at revision one and includes that revision in the attempt.
	if err := legacy.transact(ctx, false, func(r records) error {
		attempt, err := prepareAttempt(in, 10000)
		if err != nil {
			return err
		}
		if err := pruneRequests(r, 10000); err != nil {
			return err
		}
		if _, err := r.exec(`INSERT INTO request_attention_identities
			(identity_id, latest_revision, acknowledged_through) VALUES (?, 1, 0)`, *in.Originator.IdentityID); err != nil {
			return err
		}
		if err := (requestRows{r}).insert(attempt, in.Message, 0, false, 1); err != nil {
			return err
		}
		if _, err := r.exec(`INSERT INTO capture_entries(identity_id,kind,request_id,delivery,created_ms)
			VALUES (?,'input',?,'pending',10000)`, *in.Recipient, in.RequestID); err != nil {
			return err
		}
		if _, err := r.exec(`INSERT INTO exchange_flow
			(sender_identity_id, recipient_identity_id, kind, bucket_start_ms, count, bytes)
			VALUES (?, ?, 'talk', 0, 1, ?)`, *in.Originator.IdentityID, *in.Recipient, len(in.Message)); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	for _, table := range []string{"request_attempts", "request_attention_identities", "request_recipient_attention_identities",
		"request_delivery_policies", "focus_items", "orchestration_pending_wakes", "change_cursor", "exchange_flow", "capture_entries"} {
		wanted := snapshotRequestTestTable(t, legacy.db, table)
		actual := snapshotRequestTestTable(t, modern.db, table)
		if !reflect.DeepEqual(actual, wanted) {
			t.Fatalf("%s changed\n got %v\nwant %v", table, actual, wanted)
		}
		if (table == "focus_items" || table == "orchestration_pending_wakes") && len(actual) != 0 {
			t.Fatalf("nil policy wrote %s", table)
		}
	}
}

func snapshotRequestTestTable(t *testing.T, db *sql.DB, table string) [][]any {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), "SELECT * FROM "+table+" ORDER BY 1")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var result [][]any
	for rows.Next() {
		values := make([]any, len(columns))
		args := make([]any, len(columns))
		for i := range values {
			args[i] = &values[i]
		}
		if err := rows.Scan(args...); err != nil {
			t.Fatal(err)
		}
		result = append(result, values)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestExplicitPaneRequestNeverHolds(t *testing.T) {
	parallelStorageFixture(t)
	store := holdStorageFixture(t)
	ctx := t.Context()
	in := optIntoRequestHold(holdRequest())
	in.Route = paneRequest(in.RequestID).Route
	prepared, err := NewRequestService(store, &requestClock{ms: 10000}).Prepare(ctx, in)
	if err != nil || prepared.DigestUntilMs != nil {
		t.Fatalf("explicit pane: %+v %v", prepared, err)
	}
	var status core.AttemptStatus
	var wait bool
	var mode core.RequestDeliveryMode
	if err := store.db.QueryRowContext(ctx, `SELECT a.status,a.wait_active,p.mode FROM request_attempts a JOIN request_delivery_policies p
		USING(request_id) WHERE a.request_id=?`, in.RequestID).Scan(&status, &wait, &mode); err != nil ||
		status != core.AttemptPrepared || !wait || mode != core.RequestDeliveryRequest {
		t.Fatalf("explicit pane state: %s %t %s %v", status, wait, mode, err)
	}
	for _, table := range []string{"focus_items", "orchestration_pending_wakes"} {
		if len(snapshotRequestTestTable(t, store.db, table)) != 0 {
			t.Fatalf("explicit routing wrote %s", table)
		}
	}
}

func TestRequestHoldQueuesAtomicallyAndSnapshotsStoredActivity(t *testing.T) {
	parallelStorageFixture(t)
	store := holdStorageFixture(t)
	ctx := t.Context()
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	if _, err := store.db.ExecContext(ctx, `UPDATE bindings SET runtime_state='running',runtime_pid=601,runtime_start_identity='provider',
		observed_provider_session_id='session',launch_owner_pid=600,launch_owner_start_identity='owner' WHERE id=?`, binding.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,
		runtime_mode,provider_session_id,driver_state,driver_state_version)
		VALUES (?,'claude','claude','default','session',
		'{"usage":{"tokens":0,"observedAtMs":9700},"activity":{"state":"working","session":"session","pid":601,"start":"provider","turn":null,"sinceMs":9500,"lastActivityMs":9800}}',3)`, bindingOwnerID); err != nil {
		t.Fatal(err)
	}

	in := optIntoRequestHold(holdRequest())
	clock := &requestClock{ms: 10000}
	svc := NewRequestService(store, clock)
	if _, err := store.db.ExecContext(ctx, `CREATE TRIGGER block_wake_marker BEFORE INSERT ON orchestration_pending_wakes
		BEGIN SELECT RAISE(ABORT,'test wake failure'); END`); err != nil {
		t.Fatal(err)
	}
	if got, err := svc.Prepare(ctx, in); err == nil || got.DigestUntilMs != nil {
		t.Fatalf("failed marker published: %+v %v", got, err)
	}
	for _, table := range []string{"request_attempts", "request_delivery_policies", "focus_items", "request_attention_identities",
		"request_recipient_attention_identities", "orchestration_pending_wakes"} {
		if len(snapshotRequestTestTable(t, store.db, table)) != 0 {
			t.Fatalf("rollback leaked %s", table)
		}
	}
	if _, err := store.db.ExecContext(ctx, "DROP TRIGGER block_wake_marker"); err != nil {
		t.Fatal(err)
	}
	prepared, err := svc.Prepare(ctx, in)
	if err != nil || prepared.DigestUntilMs == nil || *prepared.DigestUntilMs != 20000 {
		t.Fatalf("queued hold: %+v %v", prepared, err)
	}
	var status core.AttemptStatus
	var wait bool
	var kind core.DigestKind
	var phase core.DigestPhase
	var tokens, observed, heldAt uint64
	var classes uint8
	err = store.db.QueryRowContext(ctx, `SELECT a.status,a.wait_active,i.kind,i.phase_at_arrival,i.context_tokens_at_arrival,
		i.context_observed_at_ms,w.released_at_ms,w.released_classes FROM focus_items i JOIN request_attempts a USING(request_id)
		JOIN orchestration_pending_wakes w ON w.identity_id=i.identity_id WHERE a.request_id=?`, in.RequestID).
		Scan(&status, &wait, &kind, &phase, &tokens, &observed, &heldAt, &classes)
	if err != nil || status != core.AttemptQueued || wait || kind != core.DigestKindReview || phase != core.DigestPhaseWorking ||
		tokens != 0 || observed != 9700 || heldAt != 10000 || classes != digestOrdinaryClass {
		t.Fatalf("hold rows: %s %t %s %s %d %d %d %d %v", status, wait, kind, phase, tokens, observed, heldAt, classes, err)
	}
	if err := svc.BeginSend(ctx, prepared.AttemptID); err == nil {
		t.Fatal("a queued hold granted pane transport")
	}
	// An urgent request passes through focus while its ordinary neighbor stays held.
	in.RequestID, in.AttemptID = "req_2a71218a-c4c2-4d4b-98e2-8cbf8bd5fd38", "urgent-attempt"
	in.DeliveryPolicy.Urgent = true
	if got, err := svc.Enqueue(ctx, in); err != nil || got.DigestUntilMs != nil {
		t.Fatalf("urgent focus bypass: %+v %v", got, err)
	}

	q := core.DigestDueQuery{IdentityID: bindingOwnerID, NowMs: 19999}
	if wakes, err := store.DigestHeldWakes(ctx, q); err != nil || wakes {
		t.Fatalf("preflight bypassed focus: %t %v", wakes, err)
	}
	if released, err := store.WakeReleased(ctx, q); err != nil || released {
		t.Fatalf("ordinary wakes in focus: %t %v", released, err)
	}
	q.NowMs = 20000
	if wakes, err := store.DigestHeldWakes(ctx, q); err != nil || !wakes {
		t.Fatalf("preflight lost released summary: %t %v", wakes, err)
	}
	if released, err := store.WakeReleased(ctx, q); err != nil || !released {
		t.Fatalf("expired focus releases: %t %v", released, err)
	}
	claim, err := store.Claim(ctx, core.DigestClaim{IdentityID: bindingOwnerID, ChecklistID: digestTestChecklist, AttemptToken: digestTestToken,
		Opportunity: core.DigestOpportunityIdle, Kind: core.DigestProjectionIncomingSummary, NowMs: q.NowMs})
	if err != nil || claim == nil || claim.Summary == nil || claim.Summary.IncomingCount != 1 {
		t.Fatalf("real hold to frozen wake: %+v %v", claim, err)
	}
	before := snapshotRequestTestTable(t, store.db, "orchestration_pending_wakes")
	if released, err := store.WakeReleased(ctx, q); err != nil || released {
		t.Fatalf("claimed marker re-released: %t %v", released, err)
	}
	if got := snapshotRequestTestTable(t, store.db, "orchestration_pending_wakes"); !reflect.DeepEqual(got, before) {
		t.Fatalf("claimed marker changed: %v", got)
	}
}

func TestWakeCandidatesAndScanNeverRewriteAdmission(t *testing.T) {
	parallelStorageFixture(t)
	store := holdStorageFixture(t)
	ctx := t.Context()
	if _, err := store.db.ExecContext(ctx, "INSERT INTO orchestration_pending_wakes(identity_id,released_classes,released_at_ms) VALUES (?,1,11000),(?,1,11000)",
		bindingOtherID, bindingOwnerID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, "INSERT INTO orchestration_wake_clock(id,next_admission_ms) VALUES (1,95000)"); err != nil {
		t.Fatal(err)
	}
	p, err := store.WakeCandidates(ctx, 1)
	if err != nil || !reflect.DeepEqual(p.IdentityIDs, []core.IdentityID{bindingOwnerID}) || p.Clock.NextAdmissionMs != 95000 || p.Clock.ScanAfterIdentityID != nil {
		t.Fatalf("first scan page: %+v %v", p, err)
	}
	cursor := bindingOwnerID
	if err := store.AdvanceWakeScan(ctx, &cursor); err != nil {
		t.Fatal(err)
	}
	p, err = store.WakeCandidates(ctx, 1)
	if err != nil || !reflect.DeepEqual(p.IdentityIDs, []core.IdentityID{bindingOtherID}) || p.Clock.NextAdmissionMs != 95000 ||
		p.Clock.ScanAfterIdentityID == nil || *p.Clock.ScanAfterIdentityID != bindingOwnerID {
		t.Fatalf("next page: %+v %v", p, err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE identities SET retired_at_ms=20000 WHERE id=?", cursor); err != nil {
		t.Fatal(err)
	}
	if err := store.AdvanceWakeScan(ctx, &cursor); err != nil {
		t.Fatal(err)
	}
	p, err = store.WakeCandidates(ctx, 256)
	if err != nil || p.Clock.ScanAfterIdentityID != nil || p.Clock.NextAdmissionMs != 95000 ||
		!reflect.DeepEqual(p.IdentityIDs, []core.IdentityID{bindingOtherID}) {
		t.Fatalf("retired cursor reset: %+v %v", p, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	q := core.DigestDueQuery{IdentityID: bindingOtherID, NowMs: 20000}
	if _, err := store.WakeReleased(cancelled, q); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled scan: %v", err)
	}
	if pending, err := store.WakePending(ctx, bindingOtherID); err != nil || !pending {
		t.Fatalf("cancelled scan changed marker: %t %v", pending, err)
	}
	if released, err := store.WakeReleased(ctx, q); err != nil || released {
		t.Fatalf("dead marker released: %t %v", released, err)
	}
	if pending, err := store.WakePending(ctx, bindingOtherID); err != nil || pending {
		t.Fatalf("dead marker retained: %t %v", pending, err)
	}
}
