package storage

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var _ ports.OrchJobFailureRecorder = (*Storage)(nil)

// RecordJobFailure keeps the latest failed scheduled start of a message job. It
// never claims the slot. A slot that has a run did start, whatever the clock
// saw, so its failure is not recorded.
func (s *Storage) RecordJobFailure(ctx context.Context, jobID string, failure core.OrchJobFailure) (recorded bool, err error) {
	if !validJobWriteID(&jobID) || !jobWriteTime(failure.SlotMs) || !safeTime(failure.RecordedMs) {
		return false, invalidJobWrite()
	}
	err = s.transact(ctx, false, func(r records) error {
		recorded, err = affectedOne(r.exec(`INSERT INTO orchestration_job_failures(job_id,slot_ms,recorded_ms,code,message)
			SELECT id,?2,?3,?4,?5 FROM orchestration_jobs WHERE id=?1 AND removed=0 AND kind='message' AND NOT EXISTS(
				SELECT 1 FROM orchestration_job_runs WHERE job_id=?1 AND manual=0 AND (observed_slot_ms=?2 OR slot_ms=?2))
			ON CONFLICT(job_id) DO UPDATE SET slot_ms=excluded.slot_ms,recorded_ms=excluded.recorded_ms,code=excluded.code,message=excluded.message,current=1`,
			jobID, failure.SlotMs, failure.RecordedMs, failure.Code, core.CutText(failure.Message, core.OrchJobFailureMessageMax)))
		return err
	})
	return recorded && err == nil, err
}

// settleJobFailure runs with an accepted run: the slot that ran did not fail,
// and an earlier failure is history.
func settleJobFailure(r records, jobID string, slots ...int64) error {
	for _, slot := range slots {
		if _, err := r.exec("DELETE FROM orchestration_job_failures WHERE job_id=? AND slot_ms=?", jobID, slot); err != nil {
			return err
		}
	}
	_, err := r.exec("UPDATE orchestration_job_failures SET current=0 WHERE job_id=? AND current=1", jobID)
	return err
}

func readJobFailure(r records, jobID string) (*core.OrchJobFailure, error) {
	var failure core.OrchJobFailure
	err := r.one("SELECT slot_ms,recorded_ms,code,message,current FROM orchestration_job_failures WHERE job_id=?", jobID).
		Scan(&failure.SlotMs, &failure.RecordedMs, &failure.Code, &failure.Message, &failure.Current)
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &failure, nil
}
