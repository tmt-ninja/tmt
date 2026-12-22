package orchestration

import (
	"context"
	json "encoding/json/v2"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// JobHoldRequest is orchestration.job.hold: pause a job, or clear its owner,
// once that owner is gone.
type JobHoldRequest struct {
	JobID      string `json:"jobId"`
	Revision   uint64 `json:"revision"`
	ClearOwner bool   `json:"clearOwner,omitzero"`
	PausedBy   string `json:"pausedBy"`
}

type JobHoldReport struct {
	SchemaVersion int               `json:"schemaVersion"`
	Changed       bool              `json:"changed"`
	Job           *JobWriteDocument `json:"job"`
}

func DecodeJobHold(data []byte) (JobHoldRequest, bool) {
	var request JobHoldRequest
	err := json.Unmarshal(data, &request, json.RejectUnknownMembers(true))
	return request, err == nil && core.ValidUUID(request.JobID) && request.Revision > 0 &&
		core.ValidJSSafeInteger(request.Revision) && request.PausedBy != ""
}

func HoldJob(ctx context.Context, store ports.OrchJobWriter, request JobHoldRequest, now uint64) (JobHoldReport, *core.RequestFailure) {
	// A hold changes no message, and its revision fences this earlier read.
	fence, err := store.ReadJobWriteFence(ctx, core.OrchJobWriteQuery{JobID: &request.JobID})
	if err != nil {
		return JobHoldReport{}, jobReadFailure(err)
	}
	result, err := store.HoldJob(ctx, core.OrchJobHold{JobID: request.JobID, Revision: request.Revision,
		ClearOwner: request.ClearOwner, PausedBy: request.PausedBy, AtMs: int64(now)})
	if err != nil {
		return JobHoldReport{}, jobReadFailure(err)
	}
	if result.Job == nil || fence.FullMessage == nil {
		return JobHoldReport{}, jobWriteConflict()
	}
	report := JobHoldReport{SchemaVersion: 1, Changed: result.Changed, Job: jobDocument(*result.Job, *fence.FullMessage)}
	return report, boundReadOutput(report)
}
