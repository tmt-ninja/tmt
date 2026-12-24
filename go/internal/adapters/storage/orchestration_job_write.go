package storage

import (
	"context"
	"encoding/json/v2"
	"reflect"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/jobcalendar"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var _ ports.OrchJobWriter = (*Storage)(nil)

func (s *Storage) ReadJobWriteFence(ctx context.Context, q core.OrchJobWriteQuery) (core.OrchJobWriteFence, error) {
	if !validJobWriteQuery(q) {
		return core.OrchJobWriteFence{}, invalidJobWrite()
	}
	var fence core.OrchJobWriteFence
	err := s.transact(ctx, true, func(r records) error {
		var err error
		fence, err = observeJobWrite(r, q)
		return err
	})
	if err != nil {
		return core.OrchJobWriteFence{}, err
	}
	return fence, nil
}

func observeJobWrite(r records, q core.OrchJobWriteQuery) (core.OrchJobWriteFence, error) {
	fence := core.OrchJobWriteFence{Query: q}
	if err := r.one("SELECT COALESCE((SELECT revision FROM orchestration_settings WHERE id=1),0)").Scan(&fence.Revision); err != nil {
		return fence, err
	}
	if !core.ValidJSSafeInteger(fence.Revision) {
		return fence, errInvalidOrchRow
	}
	if q.JobID != nil {
		var err error
		fence.Job, fence.FullMessage, err = readJobWriteEvidence(r, *q.JobID)
		return fence, err
	}
	if q.SquadRoomID != nil {
		var last uint64
		if err := r.one("SELECT COALESCE((SELECT last_id FROM orchestration_job_legacy_counters WHERE room_id=?),0)",
			*q.SquadRoomID).Scan(&last); err != nil {
			return fence, err
		}
		if last >= core.MaxJSSafeInteger {
			return fence, jobWriteLimit()
		}
		fence.ProposedLegacy = &core.OrchJobLegacy{RoomID: string(*q.SquadRoomID), CronID: last + 1}
	}
	return fence, nil
}

func readJobWriteEvidence(r records, id string) (*core.OrchJob, *string, error) {
	jobs, err := orchJobs(r, core.OrchJobQuery{JobID: &id, Limit: 1})
	if err != nil || len(jobs) == 0 {
		return nil, nil, err
	}
	job := &jobs[0]
	var message string
	if err := r.one("SELECT message FROM orchestration_jobs WHERE id=? AND removed=0", id).Scan(&message); err != nil {
		return nil, nil, err
	}
	definition := jobWriteDefinition(job, message)
	if !validJobWriteDefinition(definition) ||
		job.Legacy != nil && (job.RoomID == nil || job.Legacy.RoomID != *job.RoomID) ||
		job.Pending != nil && (job.Pending.Revision != job.Revision || !jobWriteTime(job.Pending.SlotMs)) {
		return nil, nil, errInvalidOrchRow
	}
	return job, &message, nil
}

func (s *Storage) ApplyJobWrite(ctx context.Context, input core.OrchJobWrite) (core.OrchJobWriteResult, error) {
	expected, definition := input.Expected, input.Definition
	q := expected.Query
	if err := validateJobWrite(input); err != nil {
		return core.OrchJobWriteResult{}, err
	}
	var encode string
	if definition != nil {
		if definition.Priority == "" {
			d := *definition
			d.Priority = "normal"
			definition = &d
		}
		if !validJobWriteDefinition(*definition) {
			return core.OrchJobWriteResult{}, invalidJobWrite()
		}
		var err error
		encode, err = encodeJobWriteSchedule(definition.Schedule)
		if err != nil {
			return core.OrchJobWriteResult{}, err
		}
	}
	var id string
	if q.JobID == nil {
		var err error
		id, err = newStorageUUID()
		if err != nil {
			return core.OrchJobWriteResult{}, err
		}
	} else {
		id = *q.JobID
	}

	var result core.OrchJobWriteResult
	err := s.transact(ctx, false, func(r records) error {
		current, err := observeJobWrite(r, q)
		if err != nil {
			return err
		}
		if current.Revision != expected.Revision || !sameJobWriteEvidence(current.Job, expected.Job) ||
			!equalOptionalText(current.FullMessage, expected.FullMessage) || !reflect.DeepEqual(current.ProposedLegacy, expected.ProposedLegacy) {
			return jobWriteConflict()
		}
		if err := admitJobWrite(r, input.Actor, current, definition); err != nil {
			return err
		}
		result, err = storeJobWrite(r, current, definition, id, encode)
		return err
	})
	if err != nil {
		return core.OrchJobWriteResult{}, err
	}
	return result, nil
}

func validateJobWrite(input core.OrchJobWrite) error {
	expected, definition := input.Expected, input.Definition
	q := expected.Query
	if !validJobWriteQuery(q) || !core.ValidJSSafeInteger(expected.Revision) {
		return invalidJobWrite()
	}
	if q.JobID == nil {
		if definition == nil || expected.Job != nil || expected.FullMessage != nil {
			return invalidJobWrite()
		}
		// squad cron owns the legacy numbers and has no check jobs.
		if q.SquadRoomID != nil && definition.Check != nil {
			return invalidJobWrite()
		}
		if q.SquadRoomID != nil && (definition.RoomID == nil || *definition.RoomID != *q.SquadRoomID) {
			return invalidJobWrite()
		}
		return nil
	}
	job := expected.Job
	if job == nil {
		if definition == nil || expected.FullMessage != nil {
			return invalidJobWrite()
		}
		return requestFailure("ORCH_JOB_NOT_FOUND", "No job has this ID. List them: tmt orch job ls", 3)
	}
	if job.ID != *q.JobID || !safeTime(job.Revision) || job.Revision >= core.MaxJSSafeInteger || expected.FullMessage == nil {
		return invalidJobWrite()
	}
	if definition != nil && core.JobKind(definition.Check) != core.JobKind(job.Check) {
		return invalidJobWrite()
	}
	if definition != nil && job.Legacy != nil && (definition.RoomID == nil || string(*definition.RoomID) != job.Legacy.RoomID) {
		return invalidJobWrite()
	}
	return nil
}

func storeJobWrite(r records, current core.OrchJobWriteFence, definition *core.OrchJobDefinition, id, schedule string) (core.OrchJobWriteResult, error) {
	result := core.OrchJobWriteResult{Revision: current.Revision, Job: current.Job}
	if current.Job != nil && definition != nil && reflect.DeepEqual(jobWriteDefinition(current.Job, *current.FullMessage), *definition) {
		return result, nil
	}
	if current.Revision == core.MaxJSSafeInteger {
		return result, jobWriteLimit()
	}
	if definition == nil {
		changed, err := affectedOne(r.exec(`UPDATE orchestration_jobs SET removed=1,revision=revision+1,pending_revision=NULL,pending_ms=NULL
			WHERE id=? AND revision=? AND removed=0`, id, current.Job.Revision))
		if err != nil {
			return result, err
		}
		if !changed {
			return result, jobWriteConflict()
		}
	} else {
		if err := putJobDefinition(r, current, *definition, id, schedule); err != nil {
			return result, err
		}
	}
	if err := advanceJobConfiguration(r); err != nil {
		return result, err
	}
	result.Revision++
	result.Changed = true
	var err error
	result.Job, _, err = readJobWriteEvidence(r, id)
	return result, err
}

func putJobDefinition(r records, current core.OrchJobWriteFence, d core.OrchJobDefinition, id, schedule string) error {
	active, err := jobOwnerActive(r, d.OwnerID)
	if err != nil {
		return err
	}
	if !active {
		return requestFailure("ORCH_JOB_NO_OWNER", "Not done: this job has no owner. Give it one first: tmt orch job reassign <job> <member>", 1)
	}
	check, err := encodeJobCheck(d.Check)
	if err != nil {
		return err
	}
	if current.Job != nil {
		pauseBy, pauseAt := jobPauseFields(d.Pause)
		changed, err := affectedOne(r.exec(`UPDATE orchestration_jobs SET revision=revision+1,owner_id=?2,room_id=?3,title=?4,message=?5,
			schedule=?6,pause_by=?7,pause_ms=?8,priority=?9,low_max_wait_ms=?10,check_definition=?12,
			pending_revision=NULL,pending_ms=NULL,changed_ms=?13 WHERE id=?1 AND revision=?11 AND removed=0`,
			id, d.OwnerID, d.RoomID, d.Title, d.Message, schedule, pauseBy, pauseAt, d.Priority, d.LowMaxWaitMs, current.Job.Revision, check, time.Now().UnixMilli()))
		if err != nil {
			return err
		}
		if !changed {
			return jobWriteConflict()
		}
		return nil
	}
	legacy := current.ProposedLegacy
	if legacy != nil {
		if _, err := r.exec(`INSERT INTO orchestration_job_legacy_counters(room_id,last_id) VALUES(?,?)
			ON CONFLICT(room_id) DO UPDATE SET last_id=excluded.last_id`, legacy.RoomID, legacy.CronID); err != nil {
			return err
		}
	}
	_, err = insertJobDefinition(r, d, id, schedule, 1, legacy)
	return err
}

func jobOwnerActive(r records, owner *core.IdentityID) (bool, error) {
	if owner == nil {
		return true, nil
	}
	var active bool
	err := r.one("SELECT EXISTS(SELECT 1 FROM identities WHERE id=? AND retired_at_ms IS NULL)", *owner).Scan(&active)
	return active, err
}

func jobPauseFields(pause *core.OrchJobPause) (*string, *int64) {
	if pause == nil {
		return nil, nil
	}
	return &pause.By, &pause.AtMs
}

func insertJobDefinition(r records, d core.OrchJobDefinition, id, schedule string, revision uint64, legacy *core.OrchJobLegacy) (uint64, error) {
	var number uint64
	pauseBy, pauseAt := jobPauseFields(d.Pause)
	check, err := encodeJobCheck(d.Check)
	if err != nil {
		return 0, err
	}
	err = r.one(`INSERT INTO orchestration_jobs(id,revision,owner_id,room_id,title,message,schedule,pause_by,pause_ms,priority,low_max_wait_ms,kind,check_definition,changed_ms)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?) RETURNING number`, id, revision, d.OwnerID, d.RoomID, d.Title, d.Message, schedule, pauseBy, pauseAt,
		d.Priority, d.LowMaxWaitMs, core.JobKind(d.Check), check, time.Now().UnixMilli()).Scan(&number)
	if err != nil || legacy == nil {
		return number, err
	}
	_, err = r.exec("INSERT INTO orchestration_job_legacy(room_id,cron_id,job_id) VALUES(?,?,?)", legacy.RoomID, legacy.CronID, id)
	return number, err
}

func encodeJobCheck(check *core.JobCheck) (*string, error) {
	if check == nil {
		return nil, nil
	}
	data, err := json.Marshal(check, json.Deterministic(true))
	if err != nil {
		return nil, err
	}
	return new(string(data)), nil
}

func advanceJobConfiguration(r records) error {
	changed, err := affectedOne(r.exec(`INSERT INTO orchestration_settings(id,revision,time_zone) VALUES(1,1,NULL)
		ON CONFLICT(id) DO UPDATE SET revision=revision+1 WHERE revision<?`, core.MaxJSSafeInteger))
	if err != nil {
		return err
	}
	if !changed {
		return jobWriteLimit()
	}
	return nil
}

func jobWriteDefinition(job *core.OrchJob, message string) core.OrchJobDefinition {
	return core.OrchJobDefinition{OwnerID: job.OwnerID, RoomID: (*core.RoomID)(job.RoomID), Title: job.Title,
		Message: message, Schedule: job.Schedule, Pause: job.Pause, Priority: job.Priority, LowMaxWaitMs: job.LowMaxWaitMs, Check: job.Check}
}

func sameJobWriteEvidence(a, b *core.OrchJob) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.ID == b.ID && a.Number == b.Number && a.Revision == b.Revision &&
		reflect.DeepEqual(jobWriteDefinition(a, ""), jobWriteDefinition(b, "")) &&
		reflect.DeepEqual(a.Pending, b.Pending) && reflect.DeepEqual(a.Legacy, b.Legacy)
}

func validJobWriteQuery(q core.OrchJobWriteQuery) bool {
	return (q.JobID == nil || q.SquadRoomID == nil) && validJobWriteID(q.JobID) && validJobWriteID(q.SquadRoomID)
}

func validJobWriteID[T ~string](id *T) bool {
	return id == nil || core.ValidUUID(string(*id)) && string(*id) != "00000000-0000-0000-0000-000000000000"
}

func validJobWriteDefinition(d core.OrchJobDefinition) bool {
	if d.Check != nil {
		if field, _ := core.InvalidJobCheck(d.Message, *d.Check); field != "" {
			return false
		}
	}
	return core.ValidJobPriority(d.Priority, d.LowMaxWaitMs) && validJobWriteID(d.OwnerID) && validJobWriteID(d.RoomID) && (d.OwnerID != nil || d.Pause != nil) &&
		core.ValidExchangeText(d.Message) && strings.TrimSpace(d.Message) != "" &&
		(d.Title == nil || validJobLabel(*d.Title, 200) && strings.TrimSpace(*d.Title) != "") &&
		(d.Pause == nil || validJobLabel(d.Pause.By, 128) && jobWriteTime(d.Pause.AtMs)) &&
		len(d.Schedule.Zone) <= 128 && validOrchJobSchedule(d.Schedule)
}

func validJobLabel(value string, limit int) bool {
	return value != "" && len(value) <= limit && utf8.ValidString(value) && !strings.ContainsFunc(value, unicode.IsControl)
}

func jobWriteTime(ms int64) bool { return ms >= -core.MaxJSSafeInteger && ms <= core.MaxJSSafeInteger }

// encodeJobWriteSchedule writes native JobScheduleDocument's field order.
// Store the supplied rule: parsing it for validation can normalize the cron
// expression, while native's persisted definition copies that text verbatim.
func encodeJobWriteSchedule(schedule core.OrchJobSchedule) (string, error) {
	type scheduleTag struct {
		Kind core.OrchJobScheduleKind `json:"kind"`
		Zone string                   `json:"zone"`
	}
	tag := scheduleTag{Kind: schedule.Kind, Zone: schedule.Zone}
	var doc any
	switch schedule.Kind {
	case core.OrchJobEvery:
		doc = struct {
			scheduleTag
			Seconds  int64   `json:"seconds"`
			AnchorMs int64   `json:"anchorMs"`
			From     *string `json:"from"`
		}{tag, schedule.Seconds, schedule.AnchorMs, schedule.From}
	case core.OrchJobAt:
		doc = struct {
			scheduleTag
			At string  `json:"at"`
			On *string `json:"on"`
		}{tag, schedule.At, schedule.On}
	case core.OrchJobCron:
		doc = struct {
			scheduleTag
			Expression string `json:"expression"`
		}{tag, schedule.Expression}
	default:
		return "", invalidJobWrite()
	}
	encoded, err := output.Marshal(doc)
	if err != nil {
		return "", invalidJobWrite()
	}
	if len(encoded) > 4096 {
		return "", jobWriteLimit()
	}
	var calendar jobcalendar.Schedule
	if err := calendar.UnmarshalJSON(encoded); err != nil {
		return "", invalidJobWrite()
	}
	return string(encoded), nil
}

func invalidJobWrite() *core.RequestFailure {
	return requestFailure("ORCH_INPUT_INVALID", "Not done: one of the job's values is not valid, such as its schedule, a date or a page. Add --help to the same command to see what each value takes.", 1)
}

func jobWriteConflict() *core.RequestFailure {
	return requestFailure("ORCH_CONFLICT", "Not saved: the job or the settings changed at the same moment. Run the command again.", 5)
}

func jobWriteLimit() *core.RequestFailure {
	return requestFailure("ORCH_LIMIT", "This asks for too much at once. Choose a shorter time range or fewer jobs.", 1)
}
