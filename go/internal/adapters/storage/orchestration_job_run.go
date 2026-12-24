package storage

import (
	"context"
	"encoding/json/v2"
	"path/filepath"
	"reflect"
	"slices"

	digestsettings "github.com/tmt-ninja/tmt/go/internal/adapters/digest/settings"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/jobcalendar"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var _ ports.OrchJobRunner = (*RequestService)(nil)

type scheduledJobSlot struct {
	definition *core.OrchJobSchedule
	due        bool
	// next is the time after this one, or nil when it is the last.
	next *int64
}

func (s *RequestService) RunJob(ctx context.Context, input core.OrchJobRunInput) (core.OrchJobRunResult, error) {
	if !validJobWriteID(&input.JobID) || !safeTime(input.Revision) || !jobWriteTime(input.SlotMs) ||
		input.ManualOperationID != nil && !input.ManualOperationID.Valid() ||
		!core.ValidRetentionDays(input.RetentionDays) || !validJobRunOriginator(input.Originator) {
		return core.OrchJobRunResult{}, invalidJobWrite()
	}
	calendar, err := s.store.loadDigestCalendar(ctx)
	if err != nil {
		return core.OrchJobRunResult{}, err
	}
	if calendar.loadErr != nil {
		return core.OrchJobRunResult{}, invalidJobWrite()
	}
	var slot scheduledJobSlot
	if input.ManualOperationID == nil {
		slot, err = s.store.loadScheduledJobSlot(ctx, input.JobID, input.SlotMs)
		if err != nil {
			return core.OrchJobRunResult{}, err
		}
	}
	// Resolve optional per-recipient defaults outside the writer. An invalid
	// file only affects a new low message needing a default, never a replay.
	cfg, failure := digestsettings.LoadForTick(filepath.Join(filepath.Dir(s.store.path), "digest.toml"))
	var defaults *digestsettings.TickSettings
	if failure == nil {
		defaults = &cfg
	}
	var result core.OrchJobRunResult
	err = s.store.transact(ctx, false, func(r records) error {
		var err error
		result, err = s.runJob(r, input, slot, calendar, defaults)
		return err
	})
	if err != nil {
		return core.OrchJobRunResult{}, err
	}
	return result, nil
}

func validJobRunOriginator(originator core.Originator) bool {
	switch originator.Kind {
	case core.OriginatorUnknown:
		return originator.IdentityID == nil
	case core.OriginatorExplicit, core.OriginatorVerified:
		return originator.IdentityID != nil && validJobWriteID(originator.IdentityID)
	default:
		return false
	}
}

// A scheduled slot is checked against the exact stored schedule. Calendar
// loading and time zone I/O stay outside the transaction.
func (s *Storage) loadScheduledJobSlot(ctx context.Context, id string, slot int64) (scheduledJobSlot, error) {
	var document []byte
	err := s.db.QueryRowContext(ctx, "SELECT schedule FROM orchestration_jobs WHERE id=? AND removed=0", id).Scan(&document)
	if isNoRows(err) {
		return scheduledJobSlot{}, nil
	}
	if err != nil {
		return scheduledJobSlot{}, err
	}
	var definition core.OrchJobSchedule
	if err := json.Unmarshal(document, &definition, json.RejectUnknownMembers(true)); err != nil {
		return scheduledJobSlot{}, errInvalidOrchRow
	}
	observed := scheduledJobSlot{definition: &definition}
	var calendar jobcalendar.Schedule
	if err := calendar.UnmarshalJSON(document); err != nil {
		return observed, nil
	}
	next, exists, err := calendar.NextAfter(slot - 1)
	observed.due = err == nil && exists && next == slot
	if following, more, err := calendar.NextAfter(slot); err != nil {
		observed.due = false
	} else if more {
		observed.next = &following
	}
	return observed, nil
}

func (s *RequestService) runJob(r records, in core.OrchJobRunInput, observed scheduledJobSlot, cal digestCalendar, defaults *digestsettings.TickSettings) (core.OrchJobRunResult, error) {
	job, text, err := readJobWriteEvidence(r, in.JobID)
	if err != nil {
		return core.OrchJobRunResult{}, err
	}
	if job == nil {
		return core.OrchJobRunResult{}, requestFailure("ORCH_JOB_NOT_FOUND", "No job has this ID. List them: tmt orch job ls", 3)
	}
	if job.Revision != in.Revision {
		return core.OrchJobRunResult{}, jobWriteConflict()
	}
	if job.Check != nil {
		// A check's instruction is never sent as a message.
		return core.OrchJobRunResult{}, invalidJobWrite()
	}
	if in.ManualOperationID != nil {
		if err := admitJobSend(r, in.Actor, job.OwnerID, (*core.RoomID)(job.RoomID)); err != nil {
			return core.OrchJobRunResult{}, err
		}
	}
	sender, err := jobRunSender(r, in.Originator)
	if err != nil {
		return core.OrchJobRunResult{}, err
	}
	existing, err := recoverJobRun(r, in, *job, *text)
	if err != nil {
		return core.OrchJobRunResult{}, err
	}
	if existing != nil {
		return core.OrchJobRunResult{Outcome: core.OrchJobRunAccepted, Acceptance: existing}, nil
	}
	now, err := requestNow(s.clock)
	if err != nil || in.SlotMs > int64(now) {
		return core.OrchJobRunResult{}, invalidJobWrite()
	}
	manual := in.ManualOperationID != nil
	if !manual && (job.Pending == nil || job.Pending.SlotMs != in.SlotMs) {
		if !reflect.DeepEqual(observed.definition, &job.Schedule) {
			return core.OrchJobRunResult{}, jobWriteConflict()
		}
		// An older time may run only as the job's newest one, which the clock
		// missed, and only when the job was the same then.
		missed := (observed.next == nil || *observed.next > int64(now)) && (job.ChangedMs == nil || in.SlotMs > *job.ChangedMs)
		if !observed.due || int64(now)-in.SlotMs >= core.OrchJobObservationMs && !missed {
			return core.OrchJobRunResult{}, invalidJobWrite()
		}
	}
	if job.OwnerID == nil || job.OwnerName == nil || !job.OwnerAvailable {
		return core.OrchJobRunResult{}, jobRunNoOwner()
	}
	policy, err := readOrchPolicy(r, map[core.IdentityID]core.Name{*job.OwnerID: *job.OwnerName})
	if err != nil {
		return core.OrchJobRunResult{}, err
	}
	if !equalOptionalText(policy.TimeZone, cal.configured) {
		return core.OrchJobRunResult{}, jobWriteConflict()
	}
	effective, err := core.ResolveOrchEffective(policy, *job.OwnerID, now, cal.calendar)
	if err != nil {
		return core.OrchJobRunResult{}, err
	}
	if !manual && job.Pause != nil {
		return core.OrchJobRunResult{Outcome: core.OrchJobRunPaused}, nil
	}
	event := core.OrchJournalEntry{
		RecordedAtMs: now, Subject: core.OrchJournalSubject{Kind: core.OrchSubjectJob, ID: job.ID},
		ActorID: in.Originator.IdentityID, RecipientID: job.OwnerID,
		Action: core.OrchActionJobRun, Outcome: core.OrchOutcomeAllowed, Reason: "job_dispatch_accepted",
		ConfigurationRevision: policy.Revision, TimeZone: cal.calendar.Name(),
		Sources: []core.OrchDecisionSource{{Field: core.OrchFieldRoutine, Source: effective.Routine.Source}},
	}
	if !manual && effective.Routine.Value == core.OrchRoutineHold {
		return holdJobRun(r, *job, in.SlotMs, event)
	}
	slot := in.SlotMs
	if !manual && job.Pending != nil {
		next, err := admitHeldJobWake(r, now)
		if err != nil {
			return core.OrchJobRunResult{}, err
		}
		if next != nil {
			return core.OrchJobRunResult{Outcome: core.OrchJobRunWaiting, NextAdmissionAtMs: next}, nil
		}
		slot = job.Pending.SlotMs
	}
	return acceptJobRun(r, in, *job, *text, sender, slot, now, cal, event, defaults)
}

func jobRunSender(r records, originator core.Originator) (string, error) {
	if originator.IdentityID == nil {
		return "anonymous", nil
	}
	identity, err := r.Identities().FindByID(*originator.IdentityID)
	if err != nil {
		return "", err
	}
	if identity == nil {
		return "", requestFailure("ORCH_JOB_NOT_PERMITTED", "Not sent: the agent that asks was removed.", 1)
	}
	return string(identity.Name), nil
}

// lowWaitUnavailable covers a file that cannot be read and one that is not valid.
func lowWaitUnavailable() *core.RequestFailure {
	return requestFailure("CONFIG_ERROR", "Could not read the Digest settings. Fix digest.toml.", 1)
}

func jobRunNoOwner() *core.RequestFailure {
	return requestFailure("ORCH_JOB_NO_OWNER", "Not done: this job has no owner. Give it one first: tmt orch job reassign <job> <member>", 1)
}

func runDispatchIntent(in core.OrchJobRunInput, job core.OrchJob, text string, operation core.DispatchOperationID) dispatchIntent {
	return dispatchIntent{
		operationID: operation, recipients: []core.IdentityID{*job.OwnerID}, roomID: (*core.RoomID)(job.RoomID),
		originator: in.Originator, origin: core.RequestOriginAutomation, kind: core.RequestKindRequest,
		message: text, retentionDays: in.RetentionDays, priority: job.Priority, lowMaxWaitMs: job.LowMaxWaitMs,
	}
}

func recoverJobRun(r records, in core.OrchJobRunInput, job core.OrchJob, text string) (*core.OrchJobRunAcceptance, error) {
	var id, revision uint64
	var jobID string
	var operation core.DispatchOperationID
	var err error
	if in.ManualOperationID != nil {
		err = r.one("SELECT id,job_id,revision,operation_id FROM orchestration_job_runs WHERE operation_id=?", *in.ManualOperationID).
			Scan(&id, &jobID, &revision, &operation)
	} else {
		err = r.one(`SELECT id,job_id,revision,operation_id FROM orchestration_job_runs
			WHERE job_id=? AND observed_slot_ms=? AND manual=0`, in.JobID, in.SlotMs).Scan(&id, &jobID, &revision, &operation)
	}
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if jobID != in.JobID || revision != in.Revision {
		return nil, jobWriteConflict()
	}
	if !safeTime(id) || !operation.Valid() {
		return nil, errInvalidOrchRow
	}
	if job.OwnerID == nil {
		return nil, jobRunNoOwner()
	}
	intent := runDispatchIntent(in, job, text, operation)
	digest, err := dispatchDigest(intent)
	if err != nil {
		return nil, err
	}
	receipt, err := replayDispatch(r, intent, digest)
	if err != nil {
		return nil, err
	}
	if receipt == nil {
		return nil, errInvalidDispatchReceipt
	}
	return &core.OrchJobRunAcceptance{RunID: id, Receipt: *receipt}, nil
}

func holdJobRun(r records, job core.OrchJob, slotMs int64, event core.OrchJournalEntry) (core.OrchJobRunResult, error) {
	result := core.OrchJobRunResult{Outcome: core.OrchJobRunHeld, SlotMs: &slotMs}
	if job.Pending != nil {
		result.SlotMs = &job.Pending.SlotMs
		return result, nil
	}
	if _, err := r.exec("UPDATE orchestration_jobs SET pending_revision=revision,pending_ms=? WHERE id=?", slotMs, job.ID); err != nil {
		return result, err
	}
	event.Outcome = core.OrchOutcomeHeld
	event.Reason = "routine_hold"
	journalID, err := insertOrchJournal(r, event)
	if err != nil {
		return result, err
	}
	result.JournalID = &journalID
	return result, nil
}

func admitHeldJobWake(r records, now uint64) (*uint64, error) {
	clock, err := digestWakeClock(r)
	if err != nil {
		return nil, err
	}
	if now < clock.NextAdmissionMs {
		return &clock.NextAdmissionMs, nil
	}
	next, ok := core.CheckedDeadline(now, core.OrchWakeSpacingMs)
	if !ok {
		return nil, jobWriteLimit()
	}
	_, err = r.exec(`INSERT INTO orchestration_wake_clock(id,next_admission_ms) VALUES(1,?)
		ON CONFLICT(id) DO UPDATE SET next_admission_ms=excluded.next_admission_ms`, next)
	return nil, err
}

func acceptJobRun(r records, in core.OrchJobRunInput, job core.OrchJob, text, sender string, slot int64, now uint64,
	cal digestCalendar, event core.OrchJournalEntry, defaults *digestsettings.TickSettings) (core.OrchJobRunResult, error) {
	var result core.OrchJobRunResult
	operation := core.OrchJobOperationID(job, slot)
	if in.ManualOperationID != nil {
		operation = *in.ManualOperationID
	}
	intent := runDispatchIntent(in, job, text, operation)
	digest, err := dispatchDigest(intent)
	if err != nil {
		return result, err
	}
	// The operation identifies the job's explicit labels. Freeze any inherited
	// value only on the outgoing message so a config change cannot break replay.
	if intent.priority == "low" && intent.lowMaxWaitMs == nil {
		if defaults == nil {
			return result, lowWaitUnavailable()
		}
		intent.lowMaxWaitMs = new(defaults.LowMaxWaitMs(string(*job.OwnerID)))
	}
	receipt, created, err := dispatchInTransaction(r, intent, digest, cal, func() (uint64, *roomSendingPolicy, error) {
		// Native automation bypasses agent sending rules. Receiving still applies.
		return now, nil, nil
	})
	if err != nil {
		return result, err
	}
	accepted := core.OrchJobRunAcceptance{Receipt: receipt, Created: created}
	err = r.one(`INSERT INTO orchestration_job_runs(job_id,revision,slot_ms,observed_slot_ms,manual,operation_id,recorded_ms)
		VALUES(?,?,?,?,?,?,?) RETURNING id`, job.ID, job.Revision, slot, in.SlotMs, in.ManualOperationID != nil, operation, now).
		Scan(&accepted.RunID)
	if err != nil {
		return result, err
	}
	var ran []int64
	if in.ManualOperationID == nil {
		ran = []int64{slot, in.SlotMs}
	}
	if err := settleJobFailure(r, job.ID, ran...); err != nil {
		return result, err
	}
	if err := appendOrchJournal(r, event); err != nil {
		return result, err
	}
	if in.ManualOperationID == nil && job.Pending != nil {
		if _, err := r.exec("UPDATE orchestration_jobs SET pending_revision=NULL,pending_ms=NULL WHERE id=?", job.ID); err != nil {
			return result, err
		}
	}
	if created && slices.ContainsFunc(receipt.Items, func(item core.DispatchItem) bool { return item.Acceptance == core.DispatchQueued }) {
		accepted.Wake = &core.OrchJobRunWake{SenderName: sender, Message: text}
	}
	return core.OrchJobRunResult{Outcome: core.OrchJobRunAccepted, Acceptance: &accepted}, nil
}
