package storage

import (
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const importSourceID = "810c2707-93a3-4308-b334-3708ed04a169"
const importOtherSourceID = "a16126c8-534b-470e-b466-c3441707fd72"

func jobImportFixture() core.OrchJobImport {
	lower := core.RoomID(orchFirstJob)
	upper := core.RoomID(orchSecondJob)
	counterOnly := core.RoomID("60bffa9a-1057-4e3b-adca-b4a6dc4fbed1")
	inactive := bindingOtherID
	first := jobDefinitionFixture(" first\x00雪\r\nbody ")
	first.RoomID, first.OwnerID = &upper, &inactive
	second := jobDefinitionFixture("Second")
	second.RoomID = &lower
	third := jobDefinitionFixture("Third")
	third.RoomID, third.OwnerID = &upper, &inactive
	third.Pause = &core.OrchJobPause{By: "existing pause", AtMs: 100}
	return core.OrchJobImport{
		SourceID: importSourceID, SourceDigest: strings.Repeat("a", 64), AtMs: 2000,
		Jobs: []core.OrchLegacyJob{
			{Definition: first, Revision: 7, CronID: 3},
			{Definition: second, Revision: 2, CronID: 1},
			{Definition: third, Revision: 25, CronID: 6},
		},
		Counters: map[core.RoomID]uint64{counterOnly: 0, upper: 7, lower: 3},
	}
}

func TestJobImportKeepsNativeOrderAndExactReceipt(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	input := jobImportFixture()
	editResumeFixture(t, store, "UPDATE identities SET retired_at_ms=1000 WHERE id=?", bindingOtherID)
	editResumeFixture(t, store, `CREATE TABLE fixture_import_counter_order(room TEXT, seq INTEGER PRIMARY KEY);
		CREATE TRIGGER fixture_record_counter_order AFTER INSERT ON orchestration_job_legacy_counters
		BEGIN INSERT INTO fixture_import_counter_order(room) VALUES (NEW.room_id); END;`)
	if got, err := store.ReadJobImportReceipt(ctx, input.SourceID); err != nil || got != nil {
		t.Fatalf("unknown import receipt = %+v, %v", got, err)
	}
	got, err := store.ImportJobs(ctx, input)
	if err != nil || got.SourceID != input.SourceID || got.SourceDigest != input.SourceDigest ||
		!reflect.DeepEqual(got.Counters, input.Counters) || len(got.Jobs) != 3 {
		t.Fatalf("import receipt = %+v, %v", got, err)
	}
	wantDisplay := []string{"j1", "j2", "j3"}
	for index, ref := range got.Jobs {
		legacy := input.Jobs[index]
		fence := readJobWriteFixture(t, store, core.OrchJobWriteQuery{JobID: &ref.JobID})
		job := fence.Job
		if ref.DisplayID != wantDisplay[index] || ref.RoomID != *legacy.Definition.RoomID || ref.CronID != legacy.CronID ||
			job == nil || job.Revision != legacy.Revision || fence.FullMessage == nil || *fence.FullMessage != legacy.Definition.Message ||
			job.Legacy == nil || job.Legacy.CronID != legacy.CronID || fence.Revision != 1 {
			t.Fatalf("source job %d: ref=%+v fence=%+v", index, ref, fence)
		}
		switch index {
		case 0:
			if job.OwnerID != nil || job.Pause == nil || job.Pause.By != string(bindingOtherID) || job.Pause.AtMs != input.AtMs {
				t.Fatalf("retired owner was rebound or lost its synthesized pause: %+v", job)
			}
		case 1:
			if job.OwnerID == nil || *job.OwnerID != bindingOwnerID || job.Pause != nil {
				t.Fatalf("active owner changed: %+v", job)
			}
		case 2:
			if job.OwnerID != nil || !reflect.DeepEqual(job.Pause, legacy.Definition.Pause) {
				t.Fatalf("retired owner lost an existing pause: %+v", job)
			}
		}
	}

	var audit, document string
	if err := store.db.QueryRowContext(ctx, "SELECT group_concat(room,'|') FROM (SELECT room FROM fixture_import_counter_order ORDER BY seq)").
		Scan(&audit); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRowContext(ctx, "SELECT receipt FROM orchestration_job_imports WHERE source_id=?", input.SourceID).
		Scan(&document); err != nil {
		t.Fatal(err)
	}
	last := "60bffa9a-1057-4e3b-adca-b4a6dc4fbed1"
	wantCounters := `"counters":{"` + orchFirstJob + `":3,"` + orchSecondJob + `":7,"` + last + `":0}`
	if audit != strings.Join([]string{orchFirstJob, orchSecondJob, last}, "|") || !strings.Contains(document, wantCounters) {
		t.Fatalf("counter order: writes=%q receipt=%q", audit, document)
	}

	before := roomFixtureCursor(t, store)
	input.AtMs++
	replayed, err := store.ImportJobs(ctx, input)
	if err != nil || !reflect.DeepEqual(replayed, got) || roomFixtureCursor(t, store) != before {
		t.Fatalf("exact replay changed the receipt or cursor: %+v, %v", replayed, err)
	}
	observed, err := store.ReadJobImportReceipt(ctx, input.SourceID)
	if err != nil || observed == nil || !reflect.DeepEqual(*observed, got) || roomFixtureCursor(t, store) != before {
		t.Fatalf("read-only receipt recovery: %+v, %v", observed, err)
	}

	input.SourceDigest = strings.Repeat("b", 64)
	_, err = store.ImportJobs(ctx, input)
	requireRequestFailure(t, err, "ORCH_CONFLICT", 5)
	input.SourceID = importOtherSourceID
	input.Jobs = nil
	input.Counters = map[core.RoomID]uint64{core.RoomID(last): 0}
	_, err = store.ImportJobs(ctx, input)
	requireRequestFailure(t, err, "ORCH_CONFLICT", 5)
	if roomFixtureCursor(t, store) != before {
		t.Fatal("conflicting imports advanced the cursor")
	}
	stillAccepted, err := store.ReadJobImportReceipt(ctx, importSourceID)
	if err != nil || stillAccepted == nil || !reflect.DeepEqual(*stillAccepted, got) {
		t.Fatalf("conflicting import changed the accepted receipt: %+v, %v", stillAccepted, err)
	}
}

func TestJobImportRollsBackReceiptFailureAndRefusesMalformedDefinition(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	input := jobImportFixture()
	before := roomFixtureCursor(t, store)
	bad := input
	bad.Jobs = append([]core.OrchLegacyJob{}, input.Jobs...)
	bad.Jobs[0].Definition.Schedule.Zone = "invalid/calendar"
	_, err := store.ImportJobs(ctx, bad)
	requireRequestFailure(t, err, "ORCH_INPUT_INVALID", 1)
	bad = input
	bad.Jobs = append(append([]core.OrchLegacyJob{}, input.Jobs...), input.Jobs[0])
	_, err = store.ImportJobs(ctx, bad)
	requireRequestFailure(t, err, "ORCH_INPUT_INVALID", 1)
	editResumeFixture(t, store, `CREATE TRIGGER reject_import_receipt BEFORE INSERT ON orchestration_job_imports
		BEGIN SELECT RAISE(ABORT,'fixture import failure'); END`)
	if _, err := store.ImportJobs(ctx, input); err == nil {
		t.Fatal("injected receipt failure did not abort import")
	}
	var changes int
	if err := store.db.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM orchestration_jobs)+
		(SELECT COUNT(*) FROM orchestration_job_legacy)+(SELECT COUNT(*) FROM orchestration_job_legacy_counters)+
		(SELECT COUNT(*) FROM orchestration_job_imports)+(SELECT COUNT(*) FROM orchestration_settings)`).Scan(&changes); err != nil ||
		changes != 0 || roomFixtureCursor(t, store) != before {
		t.Fatalf("failed import left %d changed rows or advanced cursor: %v", changes, err)
	}
	editResumeFixture(t, store, "DROP TRIGGER reject_import_receipt")
	accepted, err := store.ImportJobs(ctx, input)
	if err != nil || len(accepted.Jobs) != 3 || accepted.Jobs[0].DisplayID != "j1" ||
		readJobWriteFixture(t, store, core.OrchJobWriteQuery{}).Revision != 1 {
		t.Fatalf("retry did not publish exactly once: %+v, %v", accepted, err)
	}
}
