package storage

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"path/filepath"

	digestsettings "github.com/tmt-ninja/tmt/go/internal/adapters/digest/settings"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var (
	_ ports.OrchCheckStore  = (*Storage)(nil)
	_ ports.OrchCheckRunner = (*RequestService)(nil)
)

// ReadJobCheck returns a check job with its approval and today's limits.
func (s *Storage) ReadJobCheck(ctx context.Context, jobID string, now uint64) (core.JobCheckState, error) {
	var state core.JobCheckState
	calendar, err := s.loadDigestCalendar(ctx)
	if err != nil {
		return state, err
	}
	err = s.transact(ctx, true, func(r records) error {
		var err error
		grants := s.checkGrants()
		state, err = readJobCheck(r, grants, jobID)
		if err != nil {
			return err
		}
		state.Limits, err = checkLimits(r, grants, calendar, now)
		return err
	})
	return state, err
}

func readJobCheck(r records, grants checkGrants, jobID string) (core.JobCheckState, error) {
	var state core.JobCheckState
	if !validJobWriteID(&jobID) {
		return state, invalidJobWrite()
	}
	job, message, err := readJobWriteEvidence(r, jobID)
	if err != nil {
		return state, err
	}
	if job == nil {
		return state, requestFailure("ORCH_JOB_NOT_FOUND", "No job has this ID. List them: tmt orch job ls", 3)
	}
	if job.Check == nil {
		return state, requestFailure("ORCH_JOB_NOT_CHECK", "This job sends a message. Only a check job is approved and run.", 1)
	}
	state.Job, state.Message = *job, *message
	if e := job.Check.Evaluator; e != nil && e.Custom() {
		var argv string
		err := r.one("SELECT argv FROM evaluators WHERE name=?", e.Name).Scan(&argv)
		if err == nil {
			err = json.Unmarshal([]byte(argv), &state.Argv)
		}
		if err != nil && !isNoRows(err) {
			return state, err
		}
	}
	state.Off = grants.approvalOff()
	if approval, ok := grants.Approvals[jobID]; ok {
		state.Approval = new(core.JobCheckApproval(approval))
		state.Approved = approval.Digest == state.Digest(approval.ProbePath)
	}
	return state, nil
}

// ReadCheckApproval returns the approval setting of all checks and the checks
// that depend on it.
func (s *Storage) ReadCheckApproval(ctx context.Context) (state core.CheckApprovalState, err error) {
	err = s.transact(ctx, true, func(r records) (err error) {
		state, err = checkApproval(r, s.checkGrants())
		return err
	})
	return state, err
}

// SetCheckApproval switches the approval of all checks off, or on again with
// nil. It changes no approval, and returns the state it left.
func (s *Storage) SetCheckApproval(ctx context.Context, off *core.CheckApprovalOff) (state core.CheckApprovalState, err error) {
	if off != nil && (!safeTime(off.AtMs) || !validProbePath(off.ProbePath)) {
		return state, invalidJobWrite()
	}
	err = s.changeCheckGrants(ctx, func(r records, grants *checkGrants) error {
		grants.Off = (*storedApprovalOff)(off)
		state, err = checkApproval(r, *grants)
		return err
	})
	return state, err
}

func validProbePath(path string) bool { return path != "" && len(path) <= 16384 }

func checkApproval(r records, grants checkGrants) (state core.CheckApprovalState, err error) {
	state.Off = grants.approvalOff()
	ids, err := scanRows(r, "SELECT id FROM orchestration_jobs WHERE removed=0 AND kind='check' ORDER BY number",
		func(row scanner) (id string, err error) { return id, row.Scan(&id) })
	if err != nil {
		return state, err
	}
	for _, id := range ids {
		check, err := readJobCheck(r, grants, id)
		if err != nil {
			return state, err
		}
		if !check.Approved {
			state.Unapproved = append(state.Unapproved, core.JobLabel(check.Job.Number, nil))
		}
	}
	return state, nil
}

// checkLimits returns the daily limits and what today used of them. A run whose
// evaluator never started costs nothing; one that still works or has an unknown
// cost keeps its whole reservation.
func checkLimits(r records, grants checkGrants, calendar digestCalendar, now uint64) (limits core.CheckLimits, err error) {
	if calendar.loadErr != nil {
		return limits, invalidJobWrite()
	}
	day, err := calendar.calendar.DayAt(now)
	if err != nil {
		return limits, err
	}
	start, err := calendar.calendar.Boundary(day, 0, false)
	if err != nil {
		return limits, err
	}
	limits.DailyRuns, limits.DailyMicroUSD = core.DailyLimit(grants.DailyRuns), core.DailyLimit(grants.DailyMicroUSD)
	err = r.one(`SELECT COUNT(*),COALESCE(SUM(COALESCE(cost_micro_usd,reserved_micro_usd)),0)
		FROM orchestration_job_runs WHERE evaluator_started=1 AND recorded_ms>=?`, start).Scan(&limits.Runs, &limits.SpentMicroUSD)
	return limits, err
}

// ApproveJobCheck records the user's approval of the definition they saw. An
// edit made since then is refused.
func (s *Storage) ApproveJobCheck(ctx context.Context, jobID string, approval core.JobCheckApproval) error {
	if !safeTime(approval.AtMs) || !validProbePath(approval.ProbePath) {
		return invalidJobWrite()
	}
	return s.changeCheckGrants(ctx, func(r records, grants *checkGrants) error {
		state, err := readJobCheck(r, *grants, jobID)
		if err != nil {
			return err
		}
		if state.EvaluatorGone() || approval.Digest != state.Digest(approval.ProbePath) {
			return jobWriteConflict()
		}
		if grants.Approvals == nil {
			grants.Approvals = make(map[string]storedApproval)
		}
		grants.Approvals[jobID] = storedApproval(approval)
		return nil
	})
}

func (s *Storage) RevokeJobCheck(ctx context.Context, jobID string) (changed bool, err error) {
	err = s.changeCheckGrants(ctx, func(r records, grants *checkGrants) error {
		if _, err := readJobCheck(r, *grants, jobID); err != nil {
			return err
		}
		_, changed = grants.Approvals[jobID]
		delete(grants.Approvals, jobID)
		return nil
	})
	return changed, err
}

// ReadCheckLimits returns the user's daily limits and what today used of them.
func (s *Storage) ReadCheckLimits(ctx context.Context, now uint64) (limits core.CheckLimits, err error) {
	calendar, err := s.loadDigestCalendar(ctx)
	if err != nil {
		return limits, err
	}
	err = s.transact(ctx, true, func(r records) (err error) {
		limits, err = checkLimits(r, s.checkGrants(), calendar, now)
		return err
	})
	return limits, err
}

// SetCheckLimits changes the limits that are given and keeps the other one.
func (s *Storage) SetCheckLimits(ctx context.Context, runs, microUSD *core.DailyLimit) error {
	for _, limit := range []*core.DailyLimit{runs, microUSD} {
		if limit != nil && !core.ValidJSSafeInteger(limit.Max) {
			return invalidJobWrite()
		}
	}
	return s.changeCheckGrants(ctx, func(_ records, grants *checkGrants) error {
		if runs != nil {
			grants.DailyRuns = storedLimit(*runs)
		}
		if microUSD != nil {
			grants.DailyMicroUSD = storedLimit(*microUSD)
		}
		return nil
	})
}

// CheckJobsUsing returns the jobs whose checks name a custom evaluator.
func (s *Storage) CheckJobsUsing(ctx context.Context, evaluator string) (jobs []core.OrchJob, err error) {
	err = s.transact(ctx, true, func(r records) error {
		ids, err := scanRows(r, `SELECT id FROM orchestration_jobs WHERE removed=0 AND kind='check'
			AND json_extract(check_definition,'$.evaluator.name')=? AND json_extract(check_definition,'$.evaluator.model') IS NULL ORDER BY number`,
			func(row scanner) (id string, err error) { return id, row.Scan(&id) }, evaluator)
		if err != nil {
			return err
		}
		for _, id := range ids {
			found, err := orchJobs(r, core.OrchJobQuery{JobID: &id, Limit: 1})
			if err != nil {
				return err
			}
			jobs = append(jobs, found...)
		}
		return nil
	})
	return jobs, err
}

// ClaimCheck takes one slot before anything runs, so a slot runs at most once
// and its budget is reserved. A definition that may not run is settled here.
func (s *RequestService) ClaimCheck(ctx context.Context, in core.CheckClaimInput) (core.CheckClaim, error) {
	if !validJobWriteID(&in.JobID) || !safeTime(in.Revision) || !jobWriteTime(in.SlotMs) || !core.ValidRetentionDays(in.RetentionDays) ||
		in.MissedFromMs != nil && (in.Manual || !jobWriteTime(*in.MissedFromMs) || *in.MissedFromMs >= in.SlotMs) {
		return core.CheckClaim{}, invalidJobWrite()
	}
	now, err := requestNow(s.clock)
	if err != nil || in.SlotMs > int64(now) {
		return core.CheckClaim{}, invalidJobWrite()
	}
	var claim core.CheckClaim
	err = s.settleTransaction(ctx, func(r records, settle checkSettler) error {
		claim, err = claimCheck(r, s.store.checkGrants(), in, now, settle)
		return err
	})
	if err != nil {
		return core.CheckClaim{}, err
	}
	return claim, nil
}

func claimCheck(r records, grants checkGrants, in core.CheckClaimInput, now uint64, settle checkSettler) (core.CheckClaim, error) {
	var claim core.CheckClaim
	state, err := readJobCheck(r, grants, in.JobID)
	if err != nil {
		return claim, err
	}
	job := state.Job
	if job.Revision != in.Revision {
		return claim, jobWriteConflict()
	}
	if in.Manual && job.Pause != nil && job.Pause.By == core.CheckPausedBy {
		return core.CheckClaim{Outcome: core.CheckPaused}, nil
	}
	if !in.Manual {
		var recorded bool
		if err := r.one("SELECT EXISTS(SELECT 1 FROM orchestration_job_runs WHERE job_id=? AND observed_slot_ms=? AND manual=0)",
			job.ID, in.SlotMs).Scan(&recorded); err != nil {
			return claim, err
		}
		if recorded {
			return core.CheckClaim{Outcome: core.CheckRecorded}, nil
		}
		if job.Pause != nil {
			return core.CheckClaim{Outcome: core.CheckPaused}, nil
		}
	}
	var mine, host int
	if err := r.one("SELECT COALESCE(SUM(job_id=?),0),COUNT(*) FROM orchestration_job_runs WHERE outcome='running'", job.ID).Scan(&mine, &host); err != nil {
		return claim, err
	}
	switch {
	case mine != 0 && in.Manual:
		return core.CheckClaim{Outcome: core.CheckSkipped}, nil
	case mine != 0:
		id, err := insertCheckRun(r, job, in.SlotMs, false, now, core.CheckRunSkipped)
		return core.CheckClaim{Outcome: core.CheckSkipped, RunID: id}, err
	case host >= core.MaxHostChecks:
		return core.CheckClaim{Outcome: core.CheckBusy}, nil
	}
	if in.MissedFromMs != nil {
		if err := insertMissedChecks(r, job, *in.MissedFromMs, in.SlotMs-1, now); err != nil {
			return claim, err
		}
	}
	id, err := insertCheckRun(r, job, in.SlotMs, in.Manual, now, core.CheckRunRunning)
	if err != nil {
		return claim, err
	}
	refuse := func(code core.CheckErrorCode, message string) (core.CheckClaim, error) {
		settled, err := settle.run(r, core.CheckSettleInput{RunID: id, Result: core.CheckFailed(code, message), RetentionDays: in.RetentionDays})
		return core.CheckClaim{Outcome: core.CheckRefused, RunID: id, Settled: &settled}, err
	}
	approve := " In your own terminal, run: tmt orch job approve " + core.JobLabel(job.Number, nil)
	path, allowed := state.RunPath()
	switch {
	case state.EvaluatorGone():
		return refuse(core.CheckEvaluatorMissing, "The evaluator "+job.Check.Evaluator.Name+" was removed. TMT does not use another one.")
	case !allowed && grants.problem != nil:
		return refuse(core.CheckUnapproved, "The check did not run, because TMT cannot read the user's approvals: "+grants.problem.Error()+"."+approve)
	case !allowed && state.Approval == nil:
		former, err := formerCheckGrant(r, job.ID)
		if err != nil {
			return claim, err
		}
		if former {
			return refuse(core.CheckUnapproved, "This check needs approval again. TMT now keeps approvals outside its data folder and does not copy the old ones."+approve)
		}
		return refuse(core.CheckUnapproved, "The user has not approved this check."+approve)
	case !allowed:
		return refuse(core.CheckUnapproved, "The check changed after the user approved it."+approve)
	}
	if _, err := r.exec("UPDATE orchestration_job_runs SET definition_sha256=? WHERE id=?", state.Digest(path), id); err != nil {
		return claim, err
	}
	if e := job.Check.Evaluator; e != nil {
		limits, err := checkLimits(r, grants, settle.calendar, now)
		if err != nil {
			return claim, err
		}
		if reason := limits.Refuses(e.Budget()); reason != "" {
			return refuse(core.CheckDailyCap, reason+" The user sets the limits with: tmt orch job budget")
		}
		if _, err := r.exec(`UPDATE orchestration_job_runs SET evaluator=?,model=NULLIF(?,''),effort=NULLIF(?,''),evaluator_started=1,reserved_micro_usd=? WHERE id=?`,
			e.Name, e.Model, e.Effort, e.Budget(), id); err != nil {
			return claim, err
		}
	}
	// Only now: a run that a daily limit refused above ran nothing.
	if !state.Approved {
		if _, err := r.exec("UPDATE orchestration_job_runs SET without_approval=1 WHERE id=?", id); err != nil {
			return claim, err
		}
	}
	return core.CheckClaim{Outcome: core.CheckClaimed, RunID: id, Title: core.JobLabel(job.Number, job.Title),
		Message: state.Message, Check: *job.Check, Argv: state.Argv, ProbePath: path}, nil
}

func insertCheckRun(r records, job core.OrchJob, slot int64, manual bool, now uint64, outcome core.OrchCheckOutcome) (id uint64, err error) {
	err = r.one(`INSERT INTO orchestration_job_runs(job_id,revision,slot_ms,observed_slot_ms,manual,recorded_ms,outcome)
		VALUES(?1,?2,?3,?3,?4,?5,?6) RETURNING id`, job.ID, job.Revision, slot, manual, now, outcome).Scan(&id)
	return id, err
}

func insertMissedChecks(r records, job core.OrchJob, from, through int64, now uint64) error {
	_, err := r.exec(`INSERT INTO orchestration_job_runs(job_id,revision,slot_ms,observed_slot_ms,manual,recorded_ms,outcome,missed_through_ms)
		VALUES(?1,?2,?3,?3,0,?4,'missed',?5) ON CONFLICT(job_id,observed_slot_ms) WHERE manual=0 DO NOTHING`, job.ID, job.Revision, from, now, through)
	return err
}

// LastCheckSlot is the newest scheduled slot this revision ran, skipped or
// missed. A run by hand uses no slot.
func (s *RequestService) LastCheckSlot(ctx context.Context, jobID string, revision uint64) (last *int64, err error) {
	err = s.store.transact(ctx, true, func(r records) error {
		last, err = lastCheckSlot(r, jobID, revision)
		return err
	})
	return last, err
}

func lastCheckSlot(r records, jobID string, revision uint64) (last *int64, err error) {
	err = r.one("SELECT MAX(COALESCE(missed_through_ms,slot_ms)) FROM orchestration_job_runs WHERE job_id=? AND revision=? AND manual=0",
		jobID, revision).Scan(&last)
	return last, err
}

// MissChecks records slots that passed while no clock could run them.
func (s *RequestService) MissChecks(ctx context.Context, jobID string, revision uint64, from, through int64) error {
	now, err := requestNow(s.clock)
	if err != nil || !jobWriteTime(from) || through < from || through > int64(now) {
		return invalidJobWrite()
	}
	return s.store.transact(ctx, false, func(r records) error {
		state, err := readJobCheck(r, checkGrants{}, jobID)
		if err != nil {
			return err
		}
		if state.Job.Revision != revision {
			return jobWriteConflict()
		}
		return insertMissedChecks(r, state.Job, from, through, now)
	})
}

// SettleCheck stores a finished run together with the message it sends.
func (s *RequestService) SettleCheck(ctx context.Context, in core.CheckSettleInput) (core.CheckSettled, error) {
	var settled core.CheckSettled
	err := s.settleTransaction(ctx, func(r records, settle checkSettler) (err error) {
		settled, err = settle.run(r, in)
		return err
	})
	return settled, err
}

// RecordCheckProcess clears the previous group before launch (zero) and
// records the new group after launch. A settled run cannot start another step.
func (s *RequestService) RecordCheckProcess(ctx context.Context, runID uint64, group int) error {
	return s.store.transact(ctx, false, func(r records) error {
		var id uint64
		err := r.one("UPDATE orchestration_job_runs SET process_group=NULLIF(?,0) WHERE id=? AND outcome='running' RETURNING id",
			group, runID).Scan(&id)
		if isNoRows(err) {
			return requestFailure("ORCH_CHECK_SETTLED", "This check run already ended.", 5)
		}
		return err
	})
}

// InterruptChecks never replays an unfinished run: a model may already have
// been paid for. Check the current group under the same writer that settles
// the run so a later step cannot replace the group between those operations.
func (s *RequestService) InterruptChecks(ctx context.Context, retentionDays uint64, groupGone func(int) bool) ([]core.CheckSettled, error) {
	now, err := requestNow(s.clock)
	if err != nil {
		return nil, err
	}
	var stale []uint64
	err = s.store.transact(ctx, true, func(r records) (err error) {
		stale, err = scanRows(r, "SELECT id FROM orchestration_job_runs WHERE outcome='running' AND recorded_ms<? ORDER BY id LIMIT 64",
			func(row scanner) (id uint64, err error) { return id, row.Scan(&id) }, int64(now)-core.CheckRunLimitMs)
		return err
	})
	if err != nil {
		return nil, err
	}
	var all []core.CheckSettled
	for _, id := range stale {
		var settled core.CheckSettled
		err := s.settleTransaction(ctx, func(r records, settle checkSettler) (err error) {
			var group int
			err = r.one("SELECT COALESCE(process_group,0) FROM orchestration_job_runs WHERE id=? AND outcome='running'", id).Scan(&group)
			if isNoRows(err) {
				return requestFailure("ORCH_CHECK_SETTLED", "This check run already ended.", 5)
			}
			if err != nil {
				return err
			}
			result := core.CheckFailed(core.CheckInterrupted, "The run stopped before it finished. It is not run again.")
			switch {
			case group == 0:
				result = core.CheckFailed(core.CheckCleanupUnconfirmed, "The clock stopped before it recorded the program's process group.")
			case !groupGone(group):
				result = core.CheckFailed(core.CheckCleanupUnconfirmed, fmt.Sprintf("TMT could not confirm that process group %d stopped.", group))
			}
			settled, err = settle.run(r, core.CheckSettleInput{RunID: id, RetentionDays: retentionDays,
				Evidence: core.CheckEvidence{Started: true}, Result: result})
			return err
		})
		var failure *core.RequestFailure
		if errors.As(err, &failure) && failure.Code == "ORCH_CHECK_SETTLED" {
			continue
		}
		if err != nil {
			return all, err
		}
		all = append(all, settled)
	}
	return all, nil
}

// checkSettler holds what one settling transaction loaded beforehand.
type checkSettler struct {
	calendar digestCalendar
	defaults *digestsettings.TickSettings
	now      uint64
	silent   bool
}

// settleTransaction runs one writer that may settle a check. When the message
// itself is refused, for example because the owner left, the run is still
// stored; the error streak then has no sent message, so the next run tries.
func (s *RequestService) settleTransaction(ctx context.Context, work func(records, checkSettler) error) error {
	calendar, err := s.store.loadDigestCalendar(ctx)
	if err != nil {
		return err
	}
	if calendar.loadErr != nil {
		return invalidJobWrite()
	}
	now, err := requestNow(s.clock)
	if err != nil {
		return err
	}
	settler := checkSettler{calendar: calendar, now: now}
	if cfg, failure := digestsettings.LoadForTick(filepath.Join(filepath.Dir(s.store.path), "digest.toml")); failure == nil {
		settler.defaults = &cfg
	}
	err = s.store.transact(ctx, false, func(r records) error { return work(r, settler) })
	var refused *checkMessageError
	if errors.As(err, &refused) {
		settler.silent = true
		err = s.store.transact(ctx, false, func(r records) error { return work(r, settler) })
	}
	return err
}

// checkMessageError marks a refusal of the outgoing message alone.
type checkMessageError struct{ cause error }

func (e *checkMessageError) Error() string { return e.cause.Error() }
func (e *checkMessageError) Unwrap() error { return e.cause }

func (c checkSettler) run(r records, in core.CheckSettleInput) (core.CheckSettled, error) {
	settled := core.CheckSettled{RunID: in.RunID, Result: in.Result}
	if !core.ValidRetentionDays(in.RetentionDays) || (in.Result.Status == core.CheckError) != (in.Result.Error != nil) {
		return settled, invalidJobWrite()
	}
	var slot int64
	var manual bool
	err := r.one("SELECT job_id,slot_ms,manual FROM orchestration_job_runs WHERE id=? AND outcome='running'", in.RunID).
		Scan(&settled.JobID, &slot, &manual)
	if isNoRows(err) {
		return settled, requestFailure("ORCH_CHECK_SETTLED", "This check run already ended.", 5)
	}
	if err != nil {
		return settled, err
	}
	job, _, err := readJobWriteEvidence(r, settled.JobID)
	if err != nil {
		return settled, err
	}
	if job != nil && in.Result.Error != nil && in.Result.Error.Code == core.CheckCleanupUnconfirmed {
		in.Result = core.CheckFailed(core.CheckCleanupUnconfirmed, fmt.Sprintf(
			"%s j%d is paused, so that no second process starts. Make sure that the process is gone, then run: tmt orch job resume j%d",
			in.Result.Error.Message, job.Number, job.Number))
		settled.Result = in.Result
		if job.Pause == nil {
			if _, err := r.exec(`UPDATE orchestration_jobs SET revision=revision+1,pause_by=?,pause_ms=?,pending_revision=NULL,pending_ms=NULL
				WHERE id=? AND removed=0`, core.CheckPausedBy, c.now, job.ID); err != nil {
				return settled, err
			}
		}
	}
	var operation *core.DispatchOperationID
	if job != nil && job.OwnerAvailable && !c.silent {
		if operation, settled.Acceptance, err = c.notify(r, in, *job, slot, manual); err != nil {
			return settled, err
		}
	}
	result, err := json.Marshal(in.Result, json.Deterministic(true))
	if err != nil {
		return settled, err
	}
	var code *core.CheckErrorCode
	if in.Result.Error != nil {
		code = &in.Result.Error.Code
	}
	evidence := in.Evidence
	optional := func(value string) *string {
		if value == "" {
			return nil
		}
		return &value
	}
	if _, err := r.exec(`UPDATE orchestration_job_runs SET outcome=?2,error_code=?3,result=?4,finished_ms=?5,operation_id=?6,
		evaluator_path=?7,evaluator_version=?8,auth_method=?9,input_tokens=?10,output_tokens=?11,
		evaluator_started=CASE WHEN evaluator IS NOT NULL THEN ?12 END,
		cost_micro_usd=CASE WHEN evaluator IS NOT NULL THEN ?13 END WHERE id=?1`,
		in.RunID, in.Result.Status, code, string(result), c.now, operation, optional(evidence.Path), optional(evidence.Version), optional(evidence.AuthMethod),
		evidence.InputTokens, evidence.OutputTokens, evidence.Started, evidence.CostMicroUSD); err != nil {
		return settled, err
	}
	// Message runs keep their own retention. The newest check run always stays:
	// it says whether the job is in error.
	_, err = r.exec("DELETE FROM orchestration_job_runs WHERE job_id=? AND outcome IS NOT NULL AND outcome<>'running' AND id<? AND recorded_ms<?",
		settled.JobID, in.RunID, int64(c.now)-core.CheckRunRetentionMs)
	return settled, err
}

// notify sends every alert, the first error of a streak, and one recovery when
// that error was sent. An error that paused the job is always sent.
func (c checkSettler) notify(r records, in core.CheckSettleInput, job core.OrchJob, slot int64, manual bool) (*core.DispatchOperationID, *core.OrchJobRunAcceptance, error) {
	var told bool
	if err := r.one(`SELECT EXISTS(SELECT 1 FROM orchestration_job_runs WHERE job_id=?1 AND id<?2 AND outcome='error' AND operation_id IS NOT NULL
		AND id>COALESCE((SELECT MAX(id) FROM orchestration_job_runs WHERE job_id=?1 AND id<?2 AND outcome IN ('ok','alert')),0))`,
		job.ID, in.RunID).Scan(&told); err != nil {
		return nil, nil, err
	}
	if in.Result.Status == core.CheckOK && !told || in.Result.Status == core.CheckError && told && in.Result.Error.Code != core.CheckCleanupUnconfirmed {
		return nil, nil, nil
	}
	operation := core.OrchJobOperationID(job, slot)
	if manual {
		id, err := newStorageUUID()
		if err != nil {
			return nil, nil, err
		}
		operation = core.DispatchOperationID(id)
	}
	text := core.CheckMessage(job.Number, job.Title, in.Result, told)
	intent := runDispatchIntent(core.OrchJobRunInput{Originator: core.Originator{Kind: core.OriginatorUnknown}, RetentionDays: in.RetentionDays}, job, text, operation)
	digest, err := dispatchDigest(intent)
	if err != nil {
		return nil, nil, err
	}
	if intent.priority == "low" && intent.lowMaxWaitMs == nil {
		if c.defaults == nil {
			return nil, nil, &checkMessageError{lowWaitUnavailable()}
		}
		intent.lowMaxWaitMs = new(c.defaults.LowMaxWaitMs(string(*job.OwnerID)))
	}
	receipt, created, err := dispatchInTransaction(r, intent, digest, c.calendar, func() (uint64, *roomSendingPolicy, error) {
		return c.now, nil, nil
	})
	var failure *core.RequestFailure
	if errors.As(err, &failure) {
		return nil, nil, &checkMessageError{err}
	}
	if err != nil {
		return nil, nil, err
	}
	accepted := &core.OrchJobRunAcceptance{RunID: in.RunID, Receipt: receipt, Created: created}
	if created && len(receipt.Items) == 1 && receipt.Items[0].Acceptance == core.DispatchQueued {
		accepted.Wake = &core.OrchJobRunWake{SenderName: "anonymous", Message: text}
	}
	return &operation, accepted, nil
}
