package storage

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func TestJobFailureIsNeverARunAndEndsWithOne(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	job := jobRunFixture(t, store, jobDefinitionFixture("scheduled"))
	record := func(slot int64, at uint64, code string) bool {
		t.Helper()
		recorded, err := store.RecordJobFailure(t.Context(), job.ID, core.OrchJobFailure{SlotMs: slot, RecordedMs: at, Code: code, Message: strings.Repeat("雪", 300)})
		if err != nil {
			t.Fatal(err)
		}
		return recorded
	}
	read := func() *core.OrchJobFailure {
		t.Helper()
		page, err := store.ReadJobs(t.Context(), core.OrchJobQuery{JobID: &job.ID, Limit: 1, NowMs: 300_000})
		if err != nil {
			t.Fatal(err)
		}
		if failure, failed := page.Failures[job.ID]; failed {
			return &failure
		}
		return nil
	}
	run := func(slot int64, now int64, manual *core.DispatchOperationID) core.OrchJobRunResult {
		t.Helper()
		in := core.OrchJobRunInput{JobID: job.ID, Revision: job.Revision, SlotMs: slot, RetentionDays: 1, Originator: core.Originator{Kind: core.OriginatorUnknown}}
		if manual != nil {
			in.ManualOperationID, in.Actor = manual, jobTestUser
		}
		result, err := NewRequestService(store, &requestClock{ms: now}).RunJob(t.Context(), in)
		if err != nil || result.Acceptance == nil {
			t.Fatalf("run %d = %+v, %v", slot, result, err)
		}
		return result
	}
	if read() != nil {
		t.Fatal("a new job has a failure")
	}
	// Only the latest is kept, and recording is a change that readers see.
	before := roomFixtureCursor(t, store)
	if !record(60_000, 60_001, "CONFIG_ERROR") || roomFixtureCursor(t, store) == before {
		t.Fatal("failure was not recorded as a change")
	}
	if !record(60_000, 60_002, "TICK_CALL_UNCONFIRMED") {
		t.Fatal("later failure was not recorded")
	}
	if got := read(); got == nil || *got != (core.OrchJobFailure{SlotMs: 60_000, RecordedMs: 60_002, Code: "TICK_CALL_UNCONFIRMED", Message: core.CutText(strings.Repeat("雪", 300), core.OrchJobFailureMessageMax), Current: true}) {
		t.Fatalf("latest failure = %+v", got)
	}
	// The slot stayed free. It runs once, and then it did not fail.
	if !run(60_000, 60_003, nil).Acceptance.Created || read() != nil {
		t.Fatalf("slot that ran still reads as failed: %+v", read())
	}
	if record(60_000, 60_004, "TICK_CALL_UNCONFIRMED") || read() != nil {
		t.Fatal("a slot that ran was recorded as failed")
	}
	if run(60_000, 60_005, nil).Acceptance.Created {
		t.Fatal("slot ran twice")
	}
	// A later run, also by hand, makes the failure history.
	if !record(120_000, 120_001, "CONFIG_ERROR") {
		t.Fatal("next failure was not recorded")
	}
	run(120_002, 120_002, new(manualJobOperation))
	if got := read(); got == nil || got.Current || got.SlotMs != 120_000 {
		t.Fatalf("failure after a run = %+v", got)
	}
	if !record(180_000, 180_001, "CONFIG_ERROR") || !read().Current {
		t.Fatal("a new failure is not current")
	}

	if _, err := store.RecordJobFailure(t.Context(), job.ID, core.OrchJobFailure{SlotMs: 1, RecordedMs: 1, Code: "free text"}); err == nil {
		t.Fatal("stored a code that is not one")
	}
	editResumeFixture(t, store, "UPDATE orchestration_jobs SET removed=1 WHERE id=?", job.ID)
	if record(240_000, 240_001, "CONFIG_ERROR") {
		t.Fatal("recorded a failure for a removed job")
	}
}
