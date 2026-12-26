package storage

import (
	"context"
	"encoding/json/v2"
	"errors"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var _ ports.OrchReader = (*Storage)(nil)

var errInvalidOrchRow = errors.New("invalid stored orchestration data")

func (s *Storage) SchemaVersion(ctx context.Context) (uint64, error) {
	var version uint64
	err := s.transact(ctx, true, func(r records) error {
		return r.one("SELECT COALESCE(MAX(version), 0) FROM _migrations").Scan(&version)
	})
	return version, err
}

// SchemaChangedAt is when the store took its newest form: a tmt that has run
// since before then may not be able to read it.
func (s *Storage) SchemaChangedAt(ctx context.Context) (time.Time, error) {
	var applied string
	if err := s.transact(ctx, true, func(r records) error {
		return r.one("SELECT applied_at FROM _migrations ORDER BY version DESC LIMIT 1").Scan(&applied)
	}); err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339Nano, applied)
}

func (s *Storage) WakeAdmissionMs(ctx context.Context) (uint64, error) {
	var next uint64
	err := s.transact(ctx, true, func(r records) error {
		clock, err := digestWakeClock(r)
		next = clock.NextAdmissionMs
		return err
	})
	return next, err
}

const orchSnapshotMemberLimit = 256

func (s *Storage) ReadPolicySnapshot(ctx context.Context, q core.OrchSnapshotQuery) (core.OrchSnapshotPage, error) {
	var normalized *string
	if q.MemberQuery != nil {
		name := core.NormalizeName(*q.MemberQuery)
		normalized = &name
	}
	var page core.OrchSnapshotPage
	err := s.transact(ctx, true, func(r records) error {
		members, err := readOrchMembers(r, normalized)
		if err != nil {
			return err
		}
		page.IdentityIDs = orchMemberIDs(members)
		page.Policy, err = readOrchPolicy(r, orchMemberNames(members))
		return err
	})
	if err != nil {
		return core.OrchSnapshotPage{}, err
	}
	return page, nil
}

type orchMember struct {
	id   core.IdentityID
	name core.Name
}

func readOrchMembers(r records, normalized *string) ([]orchMember, error) {
	members, err := scanOrchMembers(r, normalized)
	if err == nil && len(members) > orchSnapshotMemberLimit {
		return nil, orchReadLimit()
	}
	return members, err
}

func scanOrchMembers(r records, normalized *string) ([]orchMember, error) {
	return scanRows(r, `SELECT id,name FROM identities WHERE retired_at_ms IS NULL
		AND (?1 IS NULL OR instr(canonical_name,?1)>0)
		ORDER BY CASE WHEN ?1 IS NOT NULL AND substr(canonical_name,1,length(?1))=?1 THEN 0 ELSE 1 END,
		canonical_name COLLATE BINARY LIMIT ?2`, func(row scanner) (orchMember, error) {
		var member orchMember
		err := row.Scan(&member.id, &member.name)
		return member, err
	}, normalized, orchSnapshotMemberLimit+1)
}

func orchMemberNames(members []orchMember) map[core.IdentityID]core.Name {
	names := make(map[core.IdentityID]core.Name, len(members))
	for _, member := range members {
		names[member.id] = member.name
	}
	return names
}

func (s *Storage) ReadPlans(ctx context.Context) (core.OrchPlansPage, error) {
	var page core.OrchPlansPage
	err := s.transact(ctx, true, func(r records) error {
		if err := r.one("SELECT COALESCE((SELECT revision FROM orchestration_settings WHERE id=1),0)").
			Scan(&page.Revision); err != nil {
			return err
		}
		var err error
		page.Plans, err = orchPlans(r)
		return err
	})
	if err != nil {
		return core.OrchPlansPage{}, err
	}
	return page, nil
}

func (s *Storage) ReadJobs(ctx context.Context, q core.OrchJobQuery) (core.OrchJobReadPage, error) {
	if q.Limit == 0 || q.Limit > 128 || !safeTime(q.NowMs) || !core.ValidJSSafeInteger(q.AfterNumber) ||
		q.FullMessage && q.JobID == nil && q.Number == nil || q.Number != nil && (q.JobID != nil || !safeTime(*q.Number)) ||
		!optionalOrchID(q.RoomID) || !optionalOrchID(q.OwnerID) || !optionalOrchID(q.JobID) {
		return core.OrchJobReadPage{}, requestFailure("ORCH_INPUT_INVALID", "Not done: one of the job's values is not valid, such as its schedule, a date or a page. Add --help to the same command to see what each value takes.", 1)
	}
	calendar, err := s.loadDigestCalendar(ctx)
	if err != nil {
		return core.OrchJobReadPage{}, err
	}
	var page core.OrchJobReadPage
	err = s.transact(ctx, true, func(r records) error {
		var err error
		page.Items, err = orchJobs(r, q)
		if err != nil {
			return err
		}
		if len(page.Items) > int(q.Limit) {
			page.Items = page.Items[:q.Limit]
			next := page.Items[len(page.Items)-1].Number
			page.NextAfter = &next
		}
		owners := make(map[core.IdentityID]core.Name)
		for _, job := range page.Items {
			if job.OwnerID != nil && job.OwnerName != nil {
				owners[*job.OwnerID] = *job.OwnerName
			}
		}
		page.Policy, err = readOrchPolicy(r, owners)
		if err != nil {
			return err
		}
		page.RecentRuns = make(map[string][]core.OrchJobRun)
		page.Approved, page.LastCheckSlots = make(map[string]bool), make(map[string]int64)
		page.Failures = make(map[string]core.OrchJobFailure)
		grants := s.checkGrants()
		page.ApprovalOff = grants.Off != nil
		delivery := deliveryProjector{r: r, now: q.NowMs, calendar: calendar}
		for _, job := range page.Items {
			if job.Check != nil {
				state, err := readJobCheck(r, grants, job.ID)
				if err != nil {
					return err
				}
				page.Approved[job.ID] = state.Approved
				last, err := lastCheckSlot(r, job.ID, job.Revision)
				if err != nil {
					return err
				}
				if last != nil {
					page.LastCheckSlots[job.ID] = *last
				}
			} else if failure, err := readJobFailure(r, job.ID); err != nil {
				return err
			} else if failure != nil {
				page.Failures[job.ID] = *failure
			}
			runs, err := orchJobRuns(&delivery, job.ID)
			if err != nil {
				return err
			}
			if len(runs) > 0 {
				page.RecentRuns[job.ID] = runs
			}
		}
		if q.FullMessage && len(page.Items) == 1 {
			return r.one("SELECT message FROM orchestration_jobs WHERE id=? AND removed=0", page.Items[0].ID).
				Scan(&page.FullMessage)
		}
		return nil
	})
	if err != nil {
		return core.OrchJobReadPage{}, err
	}
	return page, nil
}

func optionalOrchID[T ~string](s *T) bool { return s == nil || core.ValidUUID(string(*s)) }

func orchJobs(r records, q core.OrchJobQuery) ([]core.OrchJob, error) {
	rows, err := r.query(`SELECT j.id,j.number,j.revision,j.owner_id,
		CASE WHEN i.retired_at_ms IS NULL THEN i.name END,j.room_id,j.title,substr(j.message,1,256),j.schedule,j.priority,j.low_max_wait_ms,j.check_definition,
		j.pause_by,j.pause_ms,j.pending_revision,j.pending_ms,l.room_id,l.cron_id,i.retired_at_ms IS NOT NULL,j.changed_ms,
		i.id IS NOT NULL AND i.retired_at_ms IS NULL AND (j.room_id IS NULL OR EXISTS(
			SELECT 1 FROM office_meeting_rooms room JOIN office_meeting_members m ON room.room_id=m.room_id
			WHERE room.room_id=j.room_id AND room.retired=0 AND m.identity_id=j.owner_id))
		FROM orchestration_jobs j LEFT JOIN orchestration_job_legacy l ON l.job_id=j.id
		LEFT JOIN identities i ON i.id=j.owner_id
		WHERE j.removed=0 AND (?1 IS NULL OR j.room_id=?1) AND (?2 IS NULL OR j.owner_id=?2)
			AND (?3 IS NULL OR j.id=?3) AND (?4 IS NULL OR j.number=?4) AND j.number>?5 ORDER BY j.number LIMIT ?6`,
		q.RoomID, q.OwnerID, q.JobID, q.Number, q.AfterNumber, int(q.Limit)+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := make([]core.OrchJob, 0, q.Limit)
	for rows.Next() {
		job, err := decodeOrchJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

func decodeOrchJob(row scanner) (core.OrchJob, error) {
	var job core.OrchJob
	var schedule, check []byte
	var pauseBy, legacyRoom *string
	var pauseMs, pendingMs *int64
	var pendingRevision, legacyID *uint64
	err := row.Scan(&job.ID, &job.Number, &job.Revision, &job.OwnerID, &job.OwnerName, &job.RoomID, &job.Title,
		&job.MessagePreview, &schedule, &job.Priority, &job.LowMaxWaitMs, &check, &pauseBy, &pauseMs, &pendingRevision, &pendingMs, &legacyRoom, &legacyID,
		&job.OwnerRetired, &job.ChangedMs, &job.OwnerAvailable)
	if err != nil {
		return job, err
	}
	if !core.ValidUUID(job.ID) || !optionalOrchID(job.RoomID) || !optionalOrchID(job.OwnerID) ||
		!safeTime(job.Number) || !safeTime(job.Revision) ||
		job.Priority == "" || !core.ValidJobPriority(job.Priority, job.LowMaxWaitMs) ||
		(pauseBy == nil) != (pauseMs == nil) || (pendingRevision == nil) != (pendingMs == nil) || (legacyRoom == nil) != (legacyID == nil) {
		return job, errInvalidOrchRow
	}
	if err := json.Unmarshal(schedule, &job.Schedule, json.RejectUnknownMembers(true)); err != nil || !validOrchJobSchedule(job.Schedule) {
		return job, errInvalidOrchRow
	}
	if check != nil {
		if err := json.Unmarshal(check, &job.Check, json.RejectUnknownMembers(true)); err != nil || job.Check == nil {
			return job, errInvalidOrchRow
		}
	}
	switch {
	case pauseBy != nil:
		job.Pause = &core.OrchJobPause{By: *pauseBy, AtMs: *pauseMs}
	case job.OwnerID == nil:
		return job, errInvalidOrchRow
	}
	if pendingRevision != nil {
		job.Pending = &core.OrchJobPending{Revision: *pendingRevision, SlotMs: *pendingMs}
	}
	if legacyRoom != nil {
		if !core.ValidUUID(*legacyRoom) || !safeTime(*legacyID) {
			return job, errInvalidOrchRow
		}
		job.Legacy = &core.OrchJobLegacy{RoomID: *legacyRoom, CronID: *legacyID}
	}
	if len(job.MessagePreview) > 256 {
		end := 256
		for !utf8.RuneStart(job.MessagePreview[end]) {
			end--
		}
		job.MessagePreview = job.MessagePreview[:end]
	}
	return job, nil
}

func validOrchJobSchedule(s core.OrchJobSchedule) bool {
	if s.Zone == "" {
		return false
	}
	switch s.Kind {
	case core.OrchJobEvery:
		return s.Seconds > 0 && s.AnchorMs >= -core.MaxJSSafeInteger && s.AnchorMs <= core.MaxJSSafeInteger && s.At == "" && s.On == nil && s.Expression == ""
	case core.OrchJobAt:
		return s.At != "" && s.Seconds == 0 && s.AnchorMs == 0 && s.From == nil && s.Expression == ""
	case core.OrchJobCron:
		return s.Expression != "" && s.Seconds == 0 && s.AnchorMs == 0 && s.From == nil && s.At == "" && s.On == nil
	default:
		return false
	}
}

func orchJobRuns(delivery *deliveryProjector, id string) ([]core.OrchJobRun, error) {
	r := delivery.r
	runs, err := scanRows(r, `SELECT j.id,j.revision,j.slot_ms,j.recorded_ms,j.operation_id,d.receipt,
		j.outcome,j.finished_ms,j.missed_through_ms,j.result,COALESCE(j.evaluator,''),COALESCE(j.model,''),COALESCE(j.effort,''),
		COALESCE(j.evaluator_started,0),COALESCE(j.evaluator_path,''),COALESCE(j.evaluator_version,''),COALESCE(j.auth_method,''),
		j.input_tokens,j.output_tokens,j.reserved_micro_usd,j.cost_micro_usd,j.without_approval
		FROM orchestration_job_runs j LEFT JOIN office_dispatch_operations d ON d.operation_id=j.operation_id
		WHERE j.job_id=? ORDER BY j.id DESC LIMIT 5`, decodeOrchJobRun, id)
	if err != nil {
		return nil, err
	}
	for i := range runs {
		if len(runs[i].Receipt.Items) == 1 {
			runs[i].Request, err = orchJobRequest(delivery, runs[i].Receipt.Items[0].RequestID)
			return runs, err
		}
	}
	return runs, nil
}

func decodeOrchJobRun(row scanner) (core.OrchJobRun, error) {
	var run core.OrchJobRun
	var check core.OrchCheckRun
	var evaluator core.EvaluatorChoice
	var operation *string
	var outcome *core.OrchCheckOutcome
	var receipt, result []byte
	if err := row.Scan(&run.ID, &run.Revision, &run.SlotMs, &run.RecordedMs, &operation, &receipt,
		&outcome, &check.FinishedMs, &check.MissedThroughMs, &result, &evaluator.Name, &evaluator.Model, &evaluator.Effort,
		&check.Started, &check.Path, &check.Version, &check.AuthMethod,
		&check.InputTokens, &check.OutputTokens, &check.ReservedMicroUSD, &check.CostMicroUSD, &check.WithoutApproval); err != nil {
		return run, err
	}
	if !safeTime(run.ID) || !safeTime(run.Revision) || !safeTime(run.RecordedMs) ||
		run.SlotMs < -core.MaxJSSafeInteger || run.SlotMs > core.MaxJSSafeInteger || operation == nil && outcome == nil {
		return run, errInvalidOrchRow
	}
	if operation != nil {
		var err error
		run.Receipt, err = decodeDispatchReceipt(receipt, core.DispatchOperationID(*operation))
		if err != nil || len(run.Receipt.Items) != 1 {
			return run, errInvalidOrchRow
		}
	}
	if outcome != nil {
		check.Outcome = *outcome
		if result != nil && json.Unmarshal(result, &check.Result, json.RejectUnknownMembers(true)) != nil {
			return run, errInvalidOrchRow
		}
		if evaluator.Name != "" {
			check.Evaluator = &evaluator
		}
		run.Check = &check
	}
	return run, nil
}

func orchJobRequest(delivery *deliveryProjector, id core.RequestID) (*core.OrchJobRequest, error) {
	attempt, err := delivery.r.Requests().FindByID(id)
	if err != nil || attempt == nil {
		return nil, err
	}
	return projectRequestHistorySummary(delivery, *attempt)
}

func projectRequestHistorySummary(delivery *deliveryProjector, attempt core.RequestAttempt) (*core.OrchJobRequest, error) {
	r, now, id := delivery.r, delivery.now, attempt.RequestID
	policy, err := deliveryPolicy(r, id)
	if err != nil {
		return nil, err
	}
	final, err := projectFinal(r, attempt, policy.mode, now)
	if err != nil {
		return nil, err
	}
	view, err := delivery.project(attempt)
	if err != nil {
		return nil, err
	}
	request := &core.OrchJobRequest{
		Attempt: attempt, Final: final, DeliveryView: view, RoomID: attempt.RoomID,
		Urgent: policy.urgent, DigestKind: policy.kind, Mode: policy.mode,
	}
	err = r.one(`SELECT a.thread_root_request_id,
		a.route_kind='inbox' AND a.recipient_attention_revision>0 AND
		MAX(a.recipient_attention_acknowledged_revision,COALESCE(c.acknowledged_through,0))>=a.recipient_attention_revision
		FROM request_attempts a
		LEFT JOIN request_recipient_attention_identities c ON c.identity_id=a.recipient_identity_id
		WHERE a.request_id=?`, id).
		Scan(&request.ParentRequestID, &request.RecipientAcknowledged)
	if err != nil {
		return nil, err
	}
	return request, nil
}
