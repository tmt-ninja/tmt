package orchestration

import (
	"context"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type JobWritePreview struct {
	SchemaVersion         int               `json:"schemaVersion"`
	ConfigurationRevision uint64            `json:"configurationRevision"`
	PreviewAtMs           uint64            `json:"previewAtMs"`
	Mutation              JobMutation       `json:"mutation"`
	Before                *JobWriteDocument `json:"before"`
	After                 *JobWriteAfter    `json:"after"`
	ValidUntilMs          *uint64           `json:"validUntilMs"`
	RequiresConsent       bool              `json:"requiresConsent"`
	ProposedLegacy        *jobLegacy        `json:"proposedLegacy,omitempty"`
	PreviewDigest         string            `json:"previewDigest,omitempty"`
}

type JobWriteDocument struct {
	ID          string       `json:"id"`
	DisplayID   string       `json:"displayId"`
	Revision    uint64       `json:"revision"`
	Definition  JobCandidate `json:"definition"`
	ManualPause *jobPause    `json:"manualPause"`
	Legacy      *jobLegacy   `json:"legacy"`
	HeldSlot    *jobSlot     `json:"heldSlot"`
}

type JobWriteAfter struct {
	JobCandidate
	ManualPause *jobPause `json:"manualPause"`
}

type JobWriteReport struct {
	SchemaVersion         int               `json:"schemaVersion"`
	RequiresConsent       bool              `json:"requiresConsent"`
	ConfigurationRevision uint64            `json:"configurationRevision"`
	Changed               bool              `json:"changed"`
	Job                   *JobWriteDocument `json:"job"`
	Removed               bool              `json:"removed"`
	Preview               JobWritePreview   `json:"preview"`
}

func (p JobWritePreview) Approval() JobApplyConsent {
	return JobApplyConsent{Revision: p.ConfigurationRevision, AtMs: p.PreviewAtMs, Digest: p.PreviewDigest}
}

func JobCandidateFor(job core.OrchJob, message string) JobCandidate {
	return JobCandidate{OwnerID: job.OwnerID, RoomID: (*core.RoomID)(job.RoomID), Title: job.Title, Message: message,
		Schedule: scheduleForJob(job.Schedule), Priority: job.Priority, LowMaxWaitMs: job.LowMaxWaitMs,
		Kind: checkKind(job.Check), Check: (*jobCheck)(job.Check)}
}

func jobDocument(job core.OrchJob, message string) *JobWriteDocument {
	doc := &JobWriteDocument{
		ID: job.ID, DisplayID: "j" + strconv.FormatUint(job.Number, 10),
		Revision: job.Revision, Definition: JobCandidateFor(job, message),
		ManualPause: (*jobPause)(job.Pause), Legacy: (*jobLegacy)(job.Legacy),
	}
	if job.Pending != nil {
		doc.HeldSlot = &jobSlot{Revision: job.Pending.Revision, AtMs: job.Pending.SlotMs}
	}
	return doc
}

func PreviewJobWrite(ctx context.Context, store ports.OrchJobWriter, resolve EvaluatorResolver, mutation JobMutation, actor *core.JobActor, at uint64) (JobWritePreview, *core.RequestFailure) {
	preview, fence, definition, failure := prepareJobWrite(ctx, store, resolve, mutation, at)
	if failure != nil {
		return JobWritePreview{}, failure
	}
	if err := store.CheckJobWrite(ctx, core.OrchJobWrite{Actor: actor, Expected: fence, Definition: definition}); err != nil {
		return JobWritePreview{}, jobReadFailure(err)
	}
	return preview, boundReadOutput(preview)
}

func ApplyJobWrite(ctx context.Context, store ports.OrchJobWriter, resolve EvaluatorResolver, mutation JobMutation, consent JobApplyConsent, actor *core.JobActor, now uint64) (JobWriteReport, *core.RequestFailure) {
	if now == 0 || !core.ValidJSSafeInteger(now) || consent.AtMs > now || !validJobDigest(consent.Digest) {
		return JobWriteReport{}, InvalidJob()
	}
	preview, fence, definition, failure := prepareJobWrite(ctx, store, resolve, mutation, consent.AtMs)
	if failure != nil {
		return JobWriteReport{}, failure
	}
	if consent.Revision != preview.ConfigurationRevision || consent.Digest != preview.PreviewDigest {
		return JobWriteReport{}, jobWriteConflict()
	}
	result, err := store.ApplyJobWrite(ctx, core.OrchJobWrite{Actor: actor, Expected: fence, Definition: definition})
	if err != nil {
		return JobWriteReport{}, jobReadFailure(err)
	}
	report := JobWriteReport{
		SchemaVersion: 1, ConfigurationRevision: result.Revision, Changed: result.Changed,
		Removed: result.Job == nil, Preview: preview,
	}
	if result.Job != nil && definition != nil {
		report.Job = jobDocument(*result.Job, definition.Message)
	}
	return report, boundReadOutput(report)
}

func prepareJobWrite(ctx context.Context, store ports.OrchJobWriter, resolve EvaluatorResolver, mutation JobMutation, at uint64) (JobWritePreview, core.OrchJobWriteFence, *core.OrchJobDefinition, *core.RequestFailure) {
	var query core.OrchJobWriteQuery
	var fence core.OrchJobWriteFence
	const noOwner = "no owner"
	if at == 0 || !core.ValidJSSafeInteger(at) {
		return JobWritePreview{}, fence, nil, InvalidJob()
	}
	if failure := mutation.validate(); failure != nil {
		return JobWritePreview{}, fence, nil, failure
	}
	if mutation.JobID != "" {
		query.JobID = &mutation.JobID
	}
	if mutation.Kind == JobAddSquad {
		query.SquadRoomID = mutation.Candidate.RoomID
	}

	fence, err := store.ReadJobWriteFence(ctx, query)
	if err != nil {
		return JobWritePreview{}, fence, nil, jobReadFailure(err)
	}
	preview := JobWritePreview{
		SchemaVersion: 1, ConfigurationRevision: fence.Revision, PreviewAtMs: at,
		Mutation: mutation, RequiresConsent: true,
	}
	var candidate JobCandidate
	var pause *core.OrchJobPause
	if query.JobID != nil {
		if fence.Job == nil || fence.FullMessage == nil {
			return JobWritePreview{}, fence, nil, MissingJob(core.OrchJobQuery{JobID: query.JobID})
		}
		if mutation.Revision != fence.Job.Revision {
			return JobWritePreview{}, fence, nil, jobWriteConflict()
		}
		preview.Before = jobDocument(*fence.Job, *fence.FullMessage)
		candidate, pause = preview.Before.Definition, fence.Job.Pause
	}
	if mutation.Candidate != nil {
		if query.JobID != nil && mutation.Candidate.Kind != candidate.Kind {
			return JobWritePreview{}, fence, nil, invalidJobField("kind", "cannot change after the job is created")
		}
		candidate = *mutation.Candidate
		if failure := resolveJobEvaluator(ctx, resolve, &candidate); failure != nil {
			return JobWritePreview{}, fence, nil, failure
		}
	}
	if mutation.Kind == JobAddSquad {
		if fence.ProposedLegacy == nil || fence.ProposedLegacy.RoomID != string(*query.SquadRoomID) {
			return JobWritePreview{}, fence, nil, InvalidJob()
		}
		preview.ProposedLegacy = (*jobLegacy)(fence.ProposedLegacy)
		if mutation.PausedBy != nil {
			pause = &core.OrchJobPause{By: *mutation.PausedBy, AtMs: int64(at)}
		}
	}
	if pause == nil && candidate.OwnerID == nil {
		pause = &core.OrchJobPause{By: noOwner, AtMs: int64(at)}
	}
	switch mutation.Kind {
	case JobPause:
		if pause == nil {
			pause = &core.OrchJobPause{By: mutation.By, AtMs: int64(at)}
		}
	case JobResume:
		if candidate.OwnerID == nil {
			return JobWritePreview{}, fence, nil, &core.RequestFailure{Code: "ORCH_JOB_NO_OWNER", Message: "Not done: this job has no owner. Give it one first: tmt orch job reassign <job> <member>", Status: 1}
		}
		pause = nil
	}
	var definition *core.OrchJobDefinition
	if mutation.Kind != JobRemove {
		if _, failure := parseJobCalendar(candidate.Schedule); failure != nil {
			return JobWritePreview{}, fence, nil, failure
		}
		preview.After = &JobWriteAfter{JobCandidate: candidate, ManualPause: (*jobPause)(pause)}
		definition = &core.OrchJobDefinition{
			OwnerID: candidate.OwnerID, RoomID: candidate.RoomID, Title: candidate.Title, Message: candidate.Message,
			Schedule: candidate.Schedule.coreSchedule(), Pause: pause,
			Priority: candidate.Priority, LowMaxWaitMs: candidate.LowMaxWaitMs, Check: (*core.JobCheck)(candidate.Check),
		}
	}
	preview.PreviewDigest, err = jobPreviewDigest(preview)
	if err != nil {
		return JobWritePreview{}, fence, nil, InvalidJob()
	}
	return preview, fence, definition, nil
}

func (schedule jobSchedule) coreSchedule() core.OrchJobSchedule {
	rule := core.OrchJobSchedule{Kind: schedule.Kind, Zone: schedule.Zone, At: schedule.At, Expression: schedule.Expression}
	switch rule.Kind {
	case core.OrchJobEvery:
		rule.Seconds, rule.AnchorMs, rule.From = *schedule.Seconds, *schedule.AnchorMs, *schedule.From
	case core.OrchJobAt:
		rule.On = *schedule.On
	}
	return rule
}

func jobWriteConflict() *core.RequestFailure {
	return &core.RequestFailure{Code: "ORCH_CONFLICT", Message: "Not saved: the job or the settings changed at the same moment. Run the command again.", Status: 5}
}
