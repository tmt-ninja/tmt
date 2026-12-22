package orchestration

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type JobWaker func(context.Context, core.DispatchItem, core.OrchJobRunWake) core.WakeState

type JobRunView struct {
	SchemaVersion     int                    `json:"schemaVersion"`
	JobID             string                 `json:"jobId"`
	Outcome           core.OrchJobRunOutcome `json:"outcome"`
	NextAdmissionAtMs *uint64                `json:"nextAdmissionAtMs,omitzero"`
	SlotMs            *int64                 `json:"slotMs,omitzero"`
	JournalID         **uint64               `json:"journalId,omitzero"`
	Created           *bool                  `json:"created,omitzero"`
	RunID             *uint64                `json:"runId,omitzero"`
	Dispatch          *DispatchView          `json:"dispatch,omitzero"`
}

type DispatchView struct {
	core.DispatchReceipt
	Wake *dispatchWakeDocument `json:"wake,omitzero"`
}

type dispatchWakeDocument struct {
	Status         string `json:"status"`
	PaneAttempted  *bool  `json:"paneAttempted"`
	AgentProcessed *bool  `json:"agentProcessed"`
}

func RunJob(ctx context.Context, runner ports.OrchJobRunner, cmd JobRunRequest, originator core.Originator, actor *core.JobActor, retentionDays uint64, wake JobWaker) (JobRunView, *core.RequestFailure) {
	result, err := runner.RunJob(ctx, core.OrchJobRunInput{
		JobID: cmd.JobID, Revision: cmd.Revision, SlotMs: cmd.SlotMs, ManualOperationID: cmd.ManualOperationID,
		Originator: originator, Actor: actor, RetentionDays: retentionDays,
	})
	if err != nil {
		return JobRunView{}, jobReadFailure(err)
	}
	view := JobRunView{SchemaVersion: 1, JobID: cmd.JobID, Outcome: result.Outcome}
	switch result.Outcome {
	case core.OrchJobRunPaused:
		return view, nil
	case core.OrchJobRunHeld:
		if result.SlotMs != nil {
			view.SlotMs, view.JournalID = result.SlotMs, &result.JournalID
			return view, nil
		}
	case core.OrchJobRunWaiting:
		if result.NextAdmissionAtMs != nil {
			view.NextAdmissionAtMs = result.NextAdmissionAtMs
			return view, nil
		}
	case core.OrchJobRunAccepted:
		a := result.Acceptance
		if a != nil && a.RunID != 0 && a.Receipt.Valid() && len(a.Receipt.Items) == 1 {
			view.Created, view.RunID = &a.Created, &a.RunID
			view.Dispatch = &DispatchView{DispatchReceipt: a.Receipt}
			item := a.Receipt.Items[0]
			if a.Created && item.Acceptance == core.DispatchQueued && a.Wake != nil && wake != nil {
				view.Dispatch.SetWake(wake(ctx, item, *a.Wake))
			}
			return view, nil
		}
	}
	return JobRunView{}, &core.RequestFailure{Code: "ORCH_STORAGE_UNAVAILABLE", Message: "Could not read or change job storage.", Status: 1}
}

// SetWake adds an invocation's advisory outcome to the wire projection only.
func (view *DispatchView) SetWake(state core.WakeState) {
	reply := &dispatchWakeDocument{Status: "unknown"}
	attempted := false
	switch state {
	case core.WakeNotAttempted:
		reply.Status, reply.PaneAttempted = "notAttempted", &attempted
	case core.WakeUnavailable:
		reply.Status, reply.PaneAttempted = "unavailable", &attempted
	case core.WakeSent:
		attempted = true
		reply.Status, reply.PaneAttempted = "sent", &attempted
	case core.WakeUncertain:
		attempted = true
		reply.Status, reply.PaneAttempted = "uncertain", &attempted
	}
	view.Wake = reply
}
