package orchestration

import (
	"context"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type JobRunPreview struct {
	SchemaVersion   int                      `json:"schemaVersion"`
	RequiresConsent bool                     `json:"requiresConsent"`
	JobID           string                   `json:"jobId"`
	Revision        uint64                   `json:"revision"`
	OperationID     core.DispatchOperationID `json:"operationId"`
	Effect          string                   `json:"effect"`
	Message         string                   `json:"message"`
	DisplayID       string                   `json:"-"`
	Check           bool                     `json:"-"`
}

// ReadJobRunPreview freezes a stored definition and operation before consent.
func ReadJobRunPreview(ctx context.Context, reader ports.OrchReader, query core.OrchJobQuery, operation core.DispatchOperationID) (JobRunPreview, *core.RequestFailure) {
	if !operation.Valid() {
		return JobRunPreview{}, &core.RequestFailure{
			Code: "ORCH_INPUT_INVALID", Message: "Operation ID must be a non-nil UUID.", Status: 1,
		}
	}
	query.Limit, query.FullMessage = 1, true
	page, err := reader.ReadJobs(ctx, query)
	if err != nil {
		return JobRunPreview{}, jobReadFailure(err)
	}
	if len(page.Items) != 1 || page.FullMessage == nil {
		return JobRunPreview{}, MissingJob(query)
	}
	job := page.Items[0]
	effect := "sendOnce"
	if job.Check != nil {
		effect = "checkOnce"
	}
	return JobRunPreview{
		SchemaVersion: 1, RequiresConsent: true, Effect: effect, Check: job.Check != nil,
		JobID: job.ID, Revision: job.Revision, OperationID: operation, Message: *page.FullMessage,
		DisplayID: "j" + strconv.FormatUint(job.Number, 10),
	}, nil
}
