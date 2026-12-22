package storage

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const manualJobOperation core.DispatchOperationID = "1396a8df-480c-43c2-b5bf-97b3076c565b"

func jobRunFixture(t *testing.T, store *Storage, d core.OrchJobDefinition) *core.OrchJob {
	t.Helper()
	return applyJobWriteFixture(t, store, readJobWriteFixture(t, store, core.OrchJobWriteQuery{}), &d).Job
}

func TestJobMessagePriority(t *testing.T) {
	parallelStorageFixture(t)
	for _, tc := range []struct {
		name, priority, want string
		wait                 *uint64
		wantMs               uint64
	}{
		{"legacy", "", "normal", nil, 0},
		{"urgent", "urgent", "urgent", nil, 0},
		{"low", "low", "low", new(uint64(31_000)), 31_000},
		{"inherited", "low", "low", nil, 90_000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			store := bindingFixture(t)
			path := filepath.Join(filepath.Dir(store.path), "digest.toml")
			if err := os.WriteFile(path, []byte("[members."+string(bindingOwnerID)+"]\nmode='auto'\nlowInterval='90s'\n"), 0600); err != nil {
				t.Fatal(err)
			}
			d := jobDefinitionFixture("check")
			d.Priority, d.LowMaxWaitMs = tc.priority, tc.wait
			job := jobRunFixture(t, store, d)
			fence := readJobWriteFixture(t, store, core.OrchJobWriteQuery{JobID: &job.ID})
			if fence.Job.Priority != tc.want || !reflect.DeepEqual(fence.Job.LowMaxWaitMs, tc.wait) {
				t.Fatalf("stored job %+v", fence.Job)
			}
			in := core.OrchJobRunInput{JobID: job.ID, Revision: job.Revision, SlotMs: 60_000, RetentionDays: 1, Originator: core.Originator{Kind: core.OriginatorUnknown}}
			service := NewRequestService(store, &requestClock{ms: 60_001})
			result, err := service.RunJob(ctx, in)
			if err != nil || result.Acceptance == nil || len(result.Acceptance.Receipt.Items) != 1 {
				t.Fatalf("dispatch: %+v %v", result, err)
			}
			id := result.Acceptance.Receipt.Items[0].RequestID
			var priority, effective string
			var wait uint64
			if err := store.db.QueryRowContext(ctx, `SELECT p.requested,p.effective,p.eligible_ms-a.prepared_at_ms
				FROM digest_priorities p JOIN request_attempts a USING(request_id) WHERE p.request_id=?`, id).Scan(&priority, &effective, &wait); err != nil || priority != tc.want || effective != tc.want || wait != tc.wantMs {
				t.Fatalf("dispatched %s/%s wait %d, %v", priority, effective, wait, err)
			}
			if err := os.WriteFile(path, []byte("lowInterval='invalid'\n"), 0600); err != nil {
				t.Fatal(err)
			}
			replay, err := service.RunJob(ctx, in)
			if err != nil || replay.Acceptance == nil || replay.Acceptance.Created || !reflect.DeepEqual(result.Acceptance.Receipt, replay.Acceptance.Receipt) {
				t.Fatalf("replay: %+v %v", replay, err)
			}
		})
	}
}

func TestManualJobRunRecoversReceiptAndNeverWakesOnReplay(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	d := jobDefinitionFixture("Exact \x00雪\r\n")
	d.Pause = &core.OrchJobPause{By: "person", AtMs: 1000}
	job := jobRunFixture(t, store, d)
	otherJob := jobRunFixture(t, store, jobDefinitionFixture("Different job"))
	editResumeFixture(t, store, "UPDATE orchestration_jobs SET pending_revision=revision,pending_ms=60000 WHERE id=?", job.ID)
	editResumeFixture(t, store, "UPDATE orchestration_settings SET time_zone='UTC' WHERE id=1")

	sender := bindingOtherID
	input := core.OrchJobRunInput{JobID: job.ID, Revision: job.Revision, SlotMs: 60000,
		Originator: core.Originator{Kind: core.OriginatorExplicit, IdentityID: &sender}, RetentionDays: 1}
	service := NewRequestService(store, &requestClock{ms: 60000})
	paused, err := service.RunJob(ctx, input)
	if err != nil || paused.Outcome != core.OrchJobRunPaused || paused.Acceptance != nil {
		t.Fatalf("scheduled paused job = %+v, %v", paused, err)
	}
	assertDispatchRows(t, store, 0, 0)

	operation := manualJobOperation
	input.ManualOperationID, input.Actor = &operation, jobTestUser
	result, err := service.RunJob(ctx, input)
	got := result.Acceptance
	if err != nil || result.Outcome != core.OrchJobRunAccepted || got == nil || !got.Created || got.Wake == nil ||
		got.Wake.Message != d.Message || got.Wake.SenderName != "Bob" || got.Receipt.OperationID != operation ||
		got.RunID != 1 || len(got.Receipt.Items) != 1 || got.Receipt.Items[0].RecipientID != bindingOwnerID {
		t.Fatalf("manual run = %+v acceptance=%+v, %v", result, got, err)
	}
	assertDispatchRows(t, store, 1, 1)
	var origin string
	if err := store.db.QueryRowContext(ctx, "SELECT origin FROM request_attempts WHERE request_id=?", got.Receipt.Items[0].RequestID).
		Scan(&origin); err != nil || origin != string(core.RequestOriginAutomation) {
		t.Fatalf("job origin = %q, %v", origin, err)
	}
	id := job.ID
	fence := readJobWriteFixture(t, store, core.OrchJobWriteQuery{JobID: &id})
	if fence.Job.Pause == nil || fence.Job.Pending == nil || fence.Job.Pending.SlotMs != 60000 {
		t.Fatalf("manual run consumed the pause or pending slot: %+v", fence.Job)
	}
	before := roomFixtureCursor(t, store)
	replay, err := NewRequestService(store, dispatchReplayClock{}).RunJob(ctx, input)
	if err != nil || replay.Outcome != core.OrchJobRunAccepted || replay.Acceptance == nil || replay.Acceptance.Created ||
		replay.Acceptance.Wake != nil || replay.Acceptance.RunID != got.RunID || !reflect.DeepEqual(replay.Acceptance.Receipt, got.Receipt) ||
		roomFixtureCursor(t, store) != before {
		t.Fatalf("replayed job = %+v acceptance=%+v, %v", replay, replay.Acceptance, err)
	}

	conflict := input
	conflict.JobID = otherJob.ID
	_, err = service.RunJob(ctx, conflict)
	requireRequestFailure(t, err, "ORCH_CONFLICT", 5)
	conflict = input
	conflict.Originator = core.Originator{Kind: core.OriginatorUnknown}
	_, err = service.RunJob(ctx, conflict)
	requireRequestFailure(t, err, "DISPATCH_IDEMPOTENCY_CONFLICT", 1)
	if roomFixtureCursor(t, store) != before {
		t.Fatal("conflicting job or sender changed the cursor")
	}

	// Replacing the real definition makes the current revision differ from the
	// accepted manual operation even with a valid request for that new revision.
	d.Message = "Changed"
	replaced := applyJobWriteFixture(t, store, fence, &d)
	conflict = input
	conflict.Revision = replaced.Job.Revision
	before = roomFixtureCursor(t, store)
	_, err = service.RunJob(ctx, conflict)
	requireRequestFailure(t, err, "ORCH_CONFLICT", 5)
	if roomFixtureCursor(t, store) != before {
		t.Fatal("conflicting accepted revision changed the cursor")
	}
	assertDispatchRows(t, store, 1, 1)
}

func TestScheduledJobRunHoldsWaitsAndRollsBackCanonicalAcceptance(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	d := jobDefinitionFixture("Automatic job")
	d.Schedule.Seconds = 1
	job := jobRunFixture(t, store, d)
	editResumeFixture(t, store, "UPDATE orchestration_settings SET time_zone='UTC' WHERE id=1")
	editResumeFixture(t, store, "INSERT INTO orchestration_focus(identity_id,revision,start_ms,end_ms) VALUES(?,1,11000,20000)", bindingOwnerID)
	clock := &requestClock{ms: 12000}
	service := NewRequestService(store, clock)
	input := core.OrchJobRunInput{JobID: job.ID, Revision: job.Revision, SlotMs: 12000,
		Originator: core.Originator{Kind: core.OriginatorUnknown}, RetentionDays: 1}
	held, err := service.RunJob(ctx, input)
	if err != nil || held.Outcome != core.OrchJobRunHeld || held.SlotMs == nil || *held.SlotMs != 12000 || held.JournalID == nil {
		t.Fatalf("first held slot = %+v, %v", held, err)
	}
	assertDispatchRows(t, store, 0, 0)
	clock.ms, input.SlotMs = 13000, 13000
	held, err = service.RunJob(ctx, input)
	if err != nil || held.Outcome != core.OrchJobRunHeld || held.SlotMs == nil || *held.SlotMs != 12000 || held.JournalID != nil {
		t.Fatalf("held slot did not coalesce: %+v, %v", held, err)
	}
	assertDispatchRows(t, store, 0, 0)
	editResumeFixture(t, store, "UPDATE orchestration_focus SET end_ms=13000 WHERE identity_id=?", bindingOwnerID)
	editResumeFixture(t, store, "INSERT INTO orchestration_wake_clock(id,next_admission_ms,scan_after_identity_id) VALUES(1,15000,?)", bindingOtherID)
	clock.ms, input.SlotMs = 14000, 14000
	before := roomFixtureCursor(t, store)
	waiting, err := service.RunJob(ctx, input)
	if err != nil || waiting.Outcome != core.OrchJobRunWaiting || waiting.NextAdmissionAtMs == nil || *waiting.NextAdmissionAtMs != 15000 ||
		waiting.Acceptance != nil || roomFixtureCursor(t, store) != before {
		t.Fatalf("waiting job changed release state: %+v, %v", waiting, err)
	}
	assertDispatchRows(t, store, 0, 0)

	clock.ms, input.SlotMs = 15000, 15000
	editResumeFixture(t, store, `CREATE TRIGGER reject_job_run BEFORE INSERT ON orchestration_job_runs
		BEGIN SELECT RAISE(ABORT,'fixture run write failure'); END`)
	if _, err := service.RunJob(ctx, input); err == nil {
		t.Fatal("injected run failure allowed acceptance")
	}
	assertDispatchRows(t, store, 0, 0)
	fence := readJobWriteFixture(t, store, core.OrchJobWriteQuery{JobID: &job.ID})
	next, err := store.WakeAdmissionMs(ctx)
	if err != nil || next != 15000 || fence.Job.Pending == nil || fence.Job.Pending.SlotMs != 12000 || roomFixtureCursor(t, store) != before {
		t.Fatalf("failed run consumed wake spacing, pending slot or cursor: %d %+v, %v", next, fence.Job, err)
	}
	editResumeFixture(t, store, "DROP TRIGGER reject_job_run")
	result, err := service.RunJob(ctx, input)
	if err != nil || result.Outcome != core.OrchJobRunAccepted || result.Acceptance == nil || !result.Acceptance.Created ||
		result.Acceptance.Wake == nil || result.Acceptance.Receipt.OperationID != core.OrchJobOperationID(*job, 12000) {
		t.Fatalf("scheduled catch-up = %+v acceptance=%+v, %v", result, result.Acceptance, err)
	}
	var actual, observed int64
	var scanAfter string
	err = store.db.QueryRowContext(ctx, `SELECT slot_ms,observed_slot_ms,(SELECT scan_after_identity_id FROM orchestration_wake_clock)
		FROM orchestration_job_runs WHERE id=?`, result.Acceptance.RunID).Scan(&actual, &observed, &scanAfter)
	if err != nil || actual != 12000 || observed != 15000 || scanAfter != string(bindingOtherID) {
		t.Fatalf("run slots = %d, %d, cursor %q, %v", actual, observed, scanAfter, err)
	}
	next, err = store.WakeAdmissionMs(ctx)
	if err != nil || next != 16000 || readJobWriteFixture(t, store, core.OrchJobWriteQuery{JobID: &job.ID}).Job.Pending != nil {
		t.Fatalf("accepted slot failed to consume pending and spacing = %d, %v", next, err)
	}
	replay, err := NewRequestService(store, dispatchReplayClock{}).RunJob(ctx, input)
	if err != nil || replay.Acceptance == nil || replay.Acceptance.Created || replay.Acceptance.Wake != nil ||
		!reflect.DeepEqual(replay.Acceptance.Receipt, result.Acceptance.Receipt) {
		t.Fatalf("observed catch-up retry = %+v, %v", replay, err)
	}
	assertDispatchRows(t, store, 1, 1)
}

func TestScheduledJobRunRequiresNativeSlotAndActiveRoomMember(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	room := putRoomFixture(t, store, testRoomID, core.RoomWrite{Name: "Job room", MemberIDs: []core.IdentityID{bindingOtherID}})
	d := jobDefinitionFixture("Run only for a room member")
	d.RoomID = &room.ID
	job := jobRunFixture(t, store, d)
	editResumeFixture(t, store, "UPDATE orchestration_settings SET time_zone='UTC' WHERE id=1")
	service := NewRequestService(store, &requestClock{ms: 420000})
	input := core.OrchJobRunInput{JobID: job.ID, Revision: job.Revision, Originator: core.Originator{Kind: core.OriginatorUnknown},
		RetentionDays: 1}
	before := roomFixtureCursor(t, store)
	for _, slot := range []int64{120000, 419999, 420001} {
		input.SlotMs = slot
		_, err := service.RunJob(ctx, input)
		requireRequestFailure(t, err, "ORCH_INPUT_INVALID", 1)
	}
	input.SlotMs = 420000
	_, err := service.RunJob(ctx, input)
	requireRequestFailure(t, err, "ORCH_JOB_NO_OWNER", 1)
	if roomFixtureCursor(t, store) != before {
		t.Fatal("invalid slot or inactive owner wrote request state")
	}
	assertDispatchRows(t, store, 0, 0)
	putRoomFixture(t, store, testRoomID, core.RoomWrite{Name: room.Name, ExpectedRevision: room.Revision,
		MemberIDs: []core.IdentityID{bindingOwnerID, bindingOtherID}})
	result, err := service.RunJob(ctx, input)
	if err != nil || result.Acceptance == nil || !result.Acceptance.Created {
		t.Fatalf("eligible Room job = %+v, %v", result, err)
	}
	var gotRoom core.RoomID
	if err := store.db.QueryRowContext(ctx, "SELECT room_id FROM request_attempts WHERE request_id=?",
		result.Acceptance.Receipt.Items[0].RequestID).Scan(&gotRoom); err != nil || gotRoom != room.ID {
		t.Fatalf("queued request room = %q, %v", gotRoom, err)
	}
}

// Native a_scheduled_request_is_sent_by_its_job_never_by_unknown reads the
// canonical receipt in a live request frame. The held projection uses it too.
func TestScheduledRequestNamesJobInWakeAndDigest(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	title := "Hourly status"
	first := jobDefinitionFixture("Post the hourly status")
	first.Title = &title
	titled := jobRunFixture(t, store, first)
	untitled := jobRunFixture(t, store, jobDefinitionFixture("Untitled reminder"))
	editResumeFixture(t, store, "UPDATE orchestration_settings SET time_zone='UTC' WHERE id=1")
	clock := &requestClock{ms: 60_000}
	service := NewRequestService(store, clock)

	for _, tc := range []struct {
		job    *core.OrchJob
		sender string
	}{
		{titled, "cron Hourly status"},
		{untitled, "cron #" + strconv.FormatUint(untitled.Number, 10)},
	} {
		now := uint64(clock.ms)
		result, err := service.RunJob(ctx, core.OrchJobRunInput{
			JobID: tc.job.ID, Revision: tc.job.Revision, SlotMs: clock.ms,
			Originator: core.Originator{Kind: core.OriginatorUnknown}, RetentionDays: 1,
		})
		if err != nil || result.Acceptance == nil || len(result.Acceptance.Receipt.Items) != 1 {
			t.Fatalf("scheduled job: %+v %v", result, err)
		}
		requestID := result.Acceptance.Receipt.Items[0].RequestID
		proof := requireClaim(t, service, core.ReleasedWakeQuery{RecipientID: bindingOwnerID, RequestID: requestID})
		read := func(want string) {
			t.Helper()
			payload, err := service.ReadClaimedWake(ctx, proof)
			if err != nil || payload == nil || payload.SenderName != want || payload.Attempt.Originator.IdentityID != nil {
				t.Fatalf("scheduled live sender: %+v %v, want %q", payload, err, want)
			}
			page, err := store.ReadChecklist(ctx, core.DigestChecklistQuery{IdentityID: bindingOwnerID, NowMs: now, Limit: 128})
			if err != nil || len(page.Items) == 0 {
				t.Fatalf("scheduled Digest inventory: %+v %v", page, err)
			}
			item := page.Items[len(page.Items)-1]
			if item.RequestID != requestID || item.SenderName == nil || string(*item.SenderName) != want ||
				item.SenderID != nil || item.FromUser {
				t.Fatalf("scheduled Digest sender: %+v, want %q", item, want)
			}
		}
		editResumeFixture(t, store, `INSERT INTO focus_items(identity_id,request_id,kind,source,created_at_ms)
			VALUES (?,?,'fyi','incoming',?)`, bindingOwnerID, requestID, now)
		read(tc.sender)
		editResumeFixture(t, store, "DELETE FROM orchestration_job_runs WHERE id=?", result.Acceptance.RunID)
		read("cron")
		clock.ms += 60_000
	}
}
