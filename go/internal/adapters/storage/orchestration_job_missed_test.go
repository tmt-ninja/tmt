package storage

import (
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func TestAMissedJobRunsOnlyForItsNewestTime(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	d := jobDefinitionFixture("Daily summary")
	d.Schedule = core.OrchJobSchedule{Kind: core.OrchJobEvery, Zone: "UTC", Seconds: 3600}
	job := jobRunFixture(t, store, d)
	if job.ChangedMs == nil || time.Since(time.UnixMilli(*job.ChangedMs)).Abs() > time.Minute {
		t.Fatalf("the job does not say when it was made: %v", job.ChangedMs)
	}
	editResumeFixture(t, store, "UPDATE orchestration_settings SET time_zone='UTC' WHERE id=1")
	const hour = int64(3_600_000)
	service := NewRequestService(store, &requestClock{ms: 5*hour + 30*60_000})
	in := core.OrchJobRunInput{JobID: job.ID, Revision: job.Revision, Originator: core.Originator{Kind: core.OriginatorUnknown}, RetentionDays: 1}
	refused := func(slot int64) {
		t.Helper()
		in.SlotMs = slot
		_, err := service.RunJob(t.Context(), in)
		requireRequestFailure(t, err, "ORCH_INPUT_INVALID", 1)
	}
	// The job was changed after that time, or at it.
	refused(5 * hour)
	editResumeFixture(t, store, "UPDATE orchestration_jobs SET changed_ms=?", 5*hour)
	refused(5 * hour)

	editResumeFixture(t, store, "UPDATE orchestration_jobs SET changed_ms=?", 5*hour-1)
	refused(4 * hour)
	in.SlotMs = 5 * hour
	for _, created := range []bool{true, false} {
		if got, err := service.RunJob(t.Context(), in); err != nil || got.Acceptance == nil || got.Acceptance.Created != created {
			t.Fatalf("missed run = %+v, %v; want created %t", got, err, created)
		}
	}
	assertDispatchRows(t, store, 1, 1)
}
