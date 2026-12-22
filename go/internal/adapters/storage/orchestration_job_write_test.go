package storage

import (
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func jobDefinitionFixture(message string) core.OrchJobDefinition {
	owner := bindingOwnerID
	return core.OrchJobDefinition{OwnerID: &owner, Message: message, Schedule: core.OrchJobSchedule{
		Kind: core.OrchJobEvery, Zone: "UTC", Seconds: 60,
	}}
}

// jobTestUser is the recorded user, who may change any job.
var jobTestUser = &core.JobActor{ID: bindingOwnerID, Name: "Ben", RecordedUser: true}

func readJobWriteFixture(t *testing.T, store *Storage, q core.OrchJobWriteQuery) core.OrchJobWriteFence {
	t.Helper()
	value, err := store.ReadJobWriteFence(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func applyJobWriteFixture(t *testing.T, store *Storage, expected core.OrchJobWriteFence, d *core.OrchJobDefinition) core.OrchJobWriteResult {
	t.Helper()
	result, err := store.ApplyJobWrite(t.Context(), core.OrchJobWrite{Actor: jobTestUser, Expected: expected, Definition: d})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestStoredJobScheduleUsesNativeOrderAndReadsOldRows(t *testing.T) {
	parallelStorageFixture(t)
	for _, row := range []struct {
		name      string
		schedule  core.OrchJobSchedule
		want, old string
	}{
		{"every from", core.OrchJobSchedule{Kind: core.OrchJobEvery, Zone: "UTC", Seconds: 3600, AnchorMs: 60000, From: new("09:00")},
			`{"kind":"every","zone":"UTC","seconds":3600,"anchorMs":60000,"from":"09:00"}`,
			`{"anchorMs":60000,"from":"09:00","kind":"every","seconds":3600,"zone":"UTC"}`},
		{"every null from", core.OrchJobSchedule{Kind: core.OrchJobEvery, Zone: "UTC", Seconds: 60},
			`{"kind":"every","zone":"UTC","seconds":60,"anchorMs":0,"from":null}`,
			`{"anchorMs":0,"from":null,"kind":"every","seconds":60,"zone":"UTC"}`},
		{"at on weekdays", core.OrchJobSchedule{Kind: core.OrchJobAt, Zone: "UTC", At: "08:30", On: new("weekdays")},
			`{"kind":"at","zone":"UTC","at":"08:30","on":"weekdays"}`,
			`{"at":"08:30","kind":"at","on":"weekdays","zone":"UTC"}`},
		{"at null on", core.OrchJobSchedule{Kind: core.OrchJobAt, Zone: "UTC", At: "08:30"},
			`{"kind":"at","zone":"UTC","at":"08:30","on":null}`,
			`{"at":"08:30","kind":"at","on":null,"zone":"UTC"}`},
		{"cron preserves expression", core.OrchJobSchedule{Kind: core.OrchJobCron, Zone: "UTC", Expression: "0  9 * * 1"},
			`{"kind":"cron","zone":"UTC","expression":"0  9 * * 1"}`,
			`{"expression":"0  9 * * 1","kind":"cron","zone":"UTC"}`},
	} {
		t.Run(row.name, func(t *testing.T) {
			store := bindingFixture(t)
			definition := jobDefinitionFixture("write a schedule")
			definition.Schedule = row.schedule
			created := applyJobWriteFixture(t, store, readJobWriteFixture(t, store, core.OrchJobWriteQuery{}), &definition)
			if created.Job == nil {
				t.Fatal("job was not created")
			}
			id := created.Job.ID
			assertStored := func(want string) {
				t.Helper()
				var got string
				if err := store.db.QueryRowContext(t.Context(), "SELECT schedule FROM orchestration_jobs WHERE id=?", id).Scan(&got); err != nil || got != want {
					t.Errorf("stored schedule = %s (%v), want %s", got, err, want)
				}
			}
			assertStored(row.want)
			editResumeFixture(t, store, "UPDATE orchestration_jobs SET schedule=? WHERE id=?", row.old, id)
			fence := readJobWriteFixture(t, store, core.OrchJobWriteQuery{JobID: &id})
			if fence.Job == nil || !reflect.DeepEqual(fence.Job.Schedule, row.schedule) {
				t.Fatalf("old sorted schedule decoded differently: %+v", fence.Job)
			}
			if got := applyJobWriteFixture(t, store, fence, &definition); got.Changed {
				t.Fatal("reapplying the same schedule rewrote a legacy row")
			}
			assertStored(row.old)
			definition.Message = "update the job"
			if got := applyJobWriteFixture(t, store, fence, &definition); !got.Changed {
				t.Fatal("job edit did not write")
			}
			assertStored(row.want)
		})
	}
}

func TestJobWriteFencesExactDefinitionGlobalRevisionAndHeldSlot(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	exact := strings.Repeat(" ", 300) + "\x00雪\r\n" + strings.Repeat("λ", 20_000)
	d := jobDefinitionFixture(exact)
	newJob := readJobWriteFixture(t, store, core.OrchJobWriteQuery{})
	if newJob.Revision != 0 || newJob.Job != nil {
		t.Fatalf("initial fence = %+v", newJob)
	}
	created := applyJobWriteFixture(t, store, newJob, &d)
	if !created.Changed || created.Revision != 1 || created.Job == nil || created.Job.Number != 1 || created.Job.Revision != 1 ||
		created.Job.MessagePreview != strings.Repeat(" ", 256) {
		t.Fatalf("created job = %+v", created)
	}
	q := core.OrchJobWriteQuery{JobID: &created.Job.ID}
	fence := readJobWriteFixture(t, store, q)
	if fence.FullMessage == nil || *fence.FullMessage != exact {
		t.Fatal("full definition lost exact text")
	}
	before := roomFixtureCursor(t, store)
	noOp := applyJobWriteFixture(t, store, fence, &d)
	if noOp.Changed || noOp.Revision != fence.Revision || !reflect.DeepEqual(noOp.Job, fence.Job) || roomFixtureCursor(t, store) != before {
		t.Fatalf("no-op advanced the revision or cursor: %+v", noOp)
	}

	other := jobDefinitionFixture("Independent job")
	applyJobWriteFixture(t, store, readJobWriteFixture(t, store, core.OrchJobWriteQuery{}), &other)
	before = roomFixtureCursor(t, store)
	d.Pause = &core.OrchJobPause{By: "person", AtMs: 1000}
	_, err := store.ApplyJobWrite(ctx, core.OrchJobWrite{Actor: jobTestUser, Expected: fence, Definition: &d})
	requireRequestFailure(t, err, "ORCH_CONFLICT", 5)
	current := readJobWriteFixture(t, store, q)
	if current.Revision != 2 || current.Job.Pause != nil || roomFixtureCursor(t, store) != before {
		t.Fatalf("stale configuration fence changed the job or cursor: %+v", current)
	}

	editResumeFixture(t, store, "UPDATE orchestration_jobs SET pending_revision=revision,pending_ms=1000 WHERE id=?", *q.JobID)
	before = roomFixtureCursor(t, store)
	_, err = store.ApplyJobWrite(ctx, core.OrchJobWrite{Actor: jobTestUser, Expected: current, Definition: &d})
	requireRequestFailure(t, err, "ORCH_CONFLICT", 5)
	current = readJobWriteFixture(t, store, q)
	if current.Job.Pending == nil || current.Job.Pending.SlotMs != 1000 || current.Job.Pause != nil || roomFixtureCursor(t, store) != before {
		t.Fatalf("stale held-slot fence changed evidence: %+v", current)
	}
	paused := applyJobWriteFixture(t, store, current, &d)
	if !paused.Changed || paused.Revision != 3 || paused.Job.Revision != 2 || paused.Job.Pending != nil ||
		!reflect.DeepEqual(paused.Job.Pause, d.Pause) {
		t.Fatalf("pause did not replace the old intent: %+v", paused)
	}
	before = roomFixtureCursor(t, store)
	again := applyJobWriteFixture(t, store, readJobWriteFixture(t, store, q), &d)
	if again.Changed || again.Revision != paused.Revision || !reflect.DeepEqual(again.Job, paused.Job) || roomFixtureCursor(t, store) != before {
		t.Fatalf("repeat pause was not a no-op: %+v", again)
	}
	d.Pause = nil
	resumed := applyJobWriteFixture(t, store, readJobWriteFixture(t, store, q), &d)
	if !resumed.Changed || resumed.Revision != 4 || resumed.Job.Revision != 3 || resumed.Job.Pause != nil {
		t.Fatalf("resume = %+v", resumed)
	}

	removed := applyJobWriteFixture(t, store, readJobWriteFixture(t, store, q), nil)
	if !removed.Changed || removed.Job != nil || removed.Revision != 5 || readJobWriteFixture(t, store, q).Job != nil {
		t.Fatalf("remove = %+v", removed)
	}
	second := applyJobWriteFixture(t, store, readJobWriteFixture(t, store, core.OrchJobWriteQuery{}), &other)
	if second.Job == nil || second.Job.Number != 3 || second.Job.ID == created.Job.ID {
		t.Fatalf("display number recycled after removal: %+v", second)
	}
}

func TestSquadJobWriteFencesLegacyCounterAndRollsBack(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	room := core.RoomID("40600da0-9b6d-48b5-8f33-152c81053048")
	editResumeFixture(t, store, "INSERT INTO orchestration_job_legacy_counters(room_id,last_id) VALUES(?,7)", room)
	q := core.OrchJobWriteQuery{SquadRoomID: &room}
	first := readJobWriteFixture(t, store, q)
	if first.ProposedLegacy == nil || first.ProposedLegacy.CronID != 8 {
		t.Fatalf("first next squad number = %+v", first.ProposedLegacy)
	}
	d := jobDefinitionFixture("Squad job")
	d.RoomID = &room
	d.Pause = &core.OrchJobPause{By: "person", AtMs: 1000}
	created := applyJobWriteFixture(t, store, first, &d)
	if !created.Changed || created.Job.Legacy == nil || created.Job.Legacy.CronID != 8 || created.Job.Pause == nil {
		t.Fatalf("create legacy job = %+v", created)
	}
	fence := readJobWriteFixture(t, store, q)
	editResumeFixture(t, store, "UPDATE orchestration_job_legacy_counters SET last_id=9 WHERE room_id=?", room)
	before := roomFixtureCursor(t, store)
	_, err := store.ApplyJobWrite(ctx, core.OrchJobWrite{Actor: jobTestUser, Expected: fence, Definition: &d})
	requireRequestFailure(t, err, "ORCH_CONFLICT", 5)
	fence = readJobWriteFixture(t, store, q)
	if fence.ProposedLegacy.CronID != 10 || fence.Revision != 1 || roomFixtureCursor(t, store) != before {
		t.Fatalf("counter conflict made a partial write: %+v", fence)
	}

	editResumeFixture(t, store, `CREATE TRIGGER reject_squad_mapping BEFORE INSERT ON orchestration_job_legacy
		BEGIN SELECT RAISE(ABORT,'fixture mapping failure'); END`)
	_, err = store.ApplyJobWrite(ctx, core.OrchJobWrite{Actor: jobTestUser, Expected: fence, Definition: &d})
	if err == nil {
		t.Fatal("injected mapping failure was ignored")
	}
	if observed := readJobWriteFixture(t, store, q); !reflect.DeepEqual(observed, fence) || roomFixtureCursor(t, store) != before {
		t.Fatalf("mapping failure leaked a write: %+v", observed)
	}
	editResumeFixture(t, store, "DROP TRIGGER reject_squad_mapping")
	second := applyJobWriteFixture(t, store, fence, &d)
	if !second.Changed || second.Job.Legacy.CronID != 10 || second.Job.Number != 2 {
		t.Fatalf("rolled-back jobs or numbers leaked: %+v", second)
	}
}

func TestJobWriteRejectsInvalidSelectorsBeforeOpeningWriter(t *testing.T) {
	store := bindingFixture(t)
	qID := orchFirstJob
	room := core.RoomID(orchSecondJob)
	d := jobDefinitionFixture("Valid candidate")
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	q := core.OrchJobWriteQuery{JobID: &qID, SquadRoomID: &room}
	_, err := store.ReadJobWriteFence(t.Context(), q)
	requireRequestFailure(t, err, "ORCH_INPUT_INVALID", 1)
	_, err = store.ApplyJobWrite(t.Context(), core.OrchJobWrite{Actor: jobTestUser, Expected: core.OrchJobWriteFence{Query: q}, Definition: &d})
	requireRequestFailure(t, err, "ORCH_INPUT_INVALID", 1)
	for _, query := range []core.OrchJobWriteQuery{{}, {JobID: &qID}, {SquadRoomID: &room}} {
		_, err = store.ApplyJobWrite(t.Context(), core.OrchJobWrite{Actor: jobTestUser, Expected: core.OrchJobWriteFence{Query: query}})
		requireRequestFailure(t, err, "ORCH_INPUT_INVALID", 1)
	}
}

func TestJobWriteRefusesRetiredOwnerAndRollsBackConfigurationFailure(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	query := core.OrchJobWriteQuery{}
	d := jobDefinitionFixture("Do not transfer")
	fence := readJobWriteFixture(t, store, query)
	editResumeFixture(t, store, "UPDATE identities SET retired_at_ms=1000 WHERE id=?", bindingOwnerID)
	before := roomFixtureCursor(t, store)
	_, err := store.ApplyJobWrite(ctx, core.OrchJobWrite{Actor: jobTestUser, Expected: fence, Definition: &d})
	requireRequestFailure(t, err, "ORCH_JOB_NO_OWNER", 1)
	if roomFixtureCursor(t, store) != before {
		t.Fatal("retired owner refusal advanced cursor")
	}
	editResumeFixture(t, store, "UPDATE identities SET retired_at_ms=NULL WHERE id=?", bindingOwnerID)

	created := applyJobWriteFixture(t, store, readJobWriteFixture(t, store, query), &d)
	selector := core.OrchJobWriteQuery{JobID: &created.Job.ID}
	fence = readJobWriteFixture(t, store, selector)
	before = roomFixtureCursor(t, store)
	editResumeFixture(t, store, `CREATE TRIGGER refuse_job_configuration BEFORE UPDATE ON orchestration_settings
		BEGIN SELECT RAISE(ABORT,'fixture configuration failure'); END`)
	d.Message = "Uncommitted"
	for _, change := range []*core.OrchJobDefinition{&d, nil} {
		if _, err := store.ApplyJobWrite(ctx, core.OrchJobWrite{Actor: jobTestUser, Expected: fence, Definition: change}); err == nil {
			t.Fatal("failed configuration update committed")
		}
		if observed := readJobWriteFixture(t, store, selector); !reflect.DeepEqual(observed, fence) || roomFixtureCursor(t, store) != before {
			t.Fatalf("failed configuration update leaked a write: %+v", observed)
		}
	}
}
