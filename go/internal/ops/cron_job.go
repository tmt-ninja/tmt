package ops

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/jobcalendar"
)

// Squad timers (tmt_ops::cron): a job, its schedule and its pause.

func cronError(code, message string) *SquadError { return newError(code, message) }

func cronCorrupt(message string) *SquadError { return cronError("SQUAD_CRON_STORE_INVALID", message) }

func scheduleError(err error) *SquadError {
	return cronError("SQUAD_CRON_SCHEDULE_INVALID", err.Error())
}

// CronSchedule wraps jobcalendar's schedule with its native document order.
type CronSchedule struct{ s *jobcalendar.Schedule }

func ParseCronSchedule(input jobcalendar.ScheduleInput, zone string, nowMS int64) (CronSchedule, *SquadError) {
	s, err := jobcalendar.Parse(input, zone, nowMS)
	if err != nil {
		return CronSchedule{}, scheduleError(err)
	}
	return CronSchedule{s}, nil
}

func LocalZone() (string, *SquadError) {
	zone, err := jobcalendar.LocalZone()
	if err != nil {
		return "", scheduleError(err)
	}
	return zone, nil
}

// NextAfter is the next slot after afterMS; false when the schedule ends.
func (c CronSchedule) NextAfter(afterMS int64) (int64, bool, *SquadError) {
	next, ok, err := c.s.NextAfter(afterMS)
	if err != nil {
		return 0, false, scheduleError(err)
	}
	return next, ok, nil
}

// Document is the schedule as serde writes it: kind and zone first.
func (c CronSchedule) Document() *Object {
	data, err := c.s.MarshalJSON()
	if err != nil {
		return Obj()
	}
	value, derr := Decode(data)
	if object, ok := value.(*Object); derr == nil && ok {
		return object
	}
	return Obj()
}

func (c CronSchedule) Equal(o CronSchedule) bool { return c.s.Equal(o.s) }

// plainJSON turns an ops value into encoding/json's shapes.
func plainJSON(value any) any {
	switch v := value.(type) {
	case *Object:
		out := map[string]any{}
		for _, key := range v.Keys() {
			out[key] = plainJSON(v.Get(key))
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = plainJSON(item)
		}
		return out
	case Number:
		return json.Number(v)
	}
	return value
}

func CronScheduleFromDocument(value any) (CronSchedule, *SquadError) {
	doc, ok := plainJSON(value).(map[string]any)
	if !ok {
		return CronSchedule{}, cronError("SQUAD_CRON_SCHEDULE_INVALID", "Missing schedule zone.")
	}
	s, err := jobcalendar.FromDocument(doc)
	if err != nil {
		return CronSchedule{}, scheduleError(err)
	}
	return CronSchedule{s}, nil
}

type CronPause struct {
	By   string
	AtMS int64
}

type CronPriority struct {
	Priority     string
	LowMaxWaitMS uint64
}

func (p CronPriority) name() string {
	if p.Priority == "" {
		return "normal"
	}
	return p.Priority
}

func (p CronPriority) valid() bool {
	switch p.name() {
	case "normal", "urgent":
		return p.LowMaxWaitMS == 0
	case "low":
		return p.LowMaxWaitMS == 0 || p.LowMaxWaitMS >= 30000 && p.LowMaxWaitMS <= 3600000
	}
	return false
}

func (p CronPriority) fields(doc *Object) *Object {
	doc.Set("priority", p.name())
	if p.LowMaxWaitMS != 0 {
		doc.Set("lowMaxWaitMs", Num(p.LowMaxWaitMS))
	}
	return doc
}

// CronJob is one squad timer: c<N> within its room.
type CronJob struct {
	CronPriority
	number   uint64
	display  string // the same job's id in tmt orch job
	RoomID   string
	OwnerID  *string
	Message  string
	Schedule CronSchedule
	Revision uint64
	Pause    *CronPause
}

func (j *CronJob) ID() string { return "c" + strconv.FormatUint(j.number, 10) }

func (j *CronJob) State() string {
	switch {
	case j.OwnerID == nil:
		return "no owner"
	case j.Pause != nil:
		return "paused"
	}
	return "on"
}

func (j *CronJob) clone() CronJob {
	copied := *j
	if j.OwnerID != nil {
		owner := *j.OwnerID
		copied.OwnerID = &owner
	}
	if j.Pause != nil {
		pause := *j.Pause
		copied.Pause = &pause
	}
	return copied
}

func (j *CronJob) Document() *Object {
	var pause any
	if j.Pause != nil {
		pause = Obj("by", j.Pause.By, "atMs", Num(j.Pause.AtMS))
	}
	return j.fields(Obj("id", j.ID(), "roomId", j.RoomID, "ownerId", optionalText(j.OwnerID), "message", j.Message,
		"schedule", j.Schedule.Document(), "revision", Num(j.Revision), "state", j.State(), "pause", pause))
}

func cronString(value any, key string) (string, *SquadError) {
	text, ok := Str(Path(value, key))
	if !ok {
		return "", cronCorrupt("Missing job " + key + ".")
	}
	return text, nil
}

func i64Of(value any) (int64, bool) {
	n, ok := value.(Number)
	if !ok {
		return 0, false
	}
	parsed, err := strconv.ParseInt(string(n), 10, 64)
	return parsed, err == nil
}

// CronJobFromDocument is Job::from_document.
func CronJobFromDocument(value any) (CronJob, *SquadError) {
	id, err := cronString(value, "id")
	if err != nil {
		return CronJob{}, err
	}
	digits, ok := strings.CutPrefix(id, "c")
	number, perr := strconv.ParseUint(strings.TrimPrefix(digits, "+"), 10, 64)
	if !ok || perr != nil || number == 0 || strings.HasPrefix(digits, "+-") {
		return CronJob{}, cronCorrupt("Invalid job id.")
	}
	var pause *CronPause
	if raw := Path(value, "pause"); raw != nil {
		by, err := cronString(raw, "by")
		if err != nil {
			return CronJob{}, err
		}
		at, ok := i64Of(Path(raw, "atMs"))
		if !ok {
			return CronJob{}, cronCorrupt("Invalid pause time.")
		}
		pause = &CronPause{by, at}
	}
	job := CronJob{number: number, Pause: pause}
	if raw := Path(value, "priority"); raw != nil {
		if job.Priority, ok = Str(raw); !ok || job.Priority == "" {
			return CronJob{}, cronCorrupt("Invalid job priority.")
		}
	}
	if raw := Path(value, "lowMaxWaitMs"); raw != nil {
		if job.LowMaxWaitMS, ok = U64(raw); !ok || job.LowMaxWaitMS == 0 {
			return CronJob{}, cronCorrupt("Invalid job max wait.")
		}
	}
	if !job.CronPriority.valid() {
		return CronJob{}, cronCorrupt("Invalid job priority or max wait.")
	}
	if job.RoomID, err = cronString(value, "roomId"); err != nil {
		return CronJob{}, err
	}
	if Path(value, "ownerId") != nil {
		owner, err := cronString(value, "ownerId")
		if err != nil {
			return CronJob{}, err
		}
		job.OwnerID = &owner
	}
	if job.Message, err = cronString(value, "message"); err != nil {
		return CronJob{}, err
	}
	schedule, serr := CronScheduleFromDocument(Path(value, "schedule"))
	if serr != nil {
		return CronJob{}, cronCorrupt(serr.Code + ": " + serr.Message)
	}
	job.Schedule = schedule
	revision, ok := U64(Path(value, "revision"))
	if !ok || revision == 0 {
		return CronJob{}, cronCorrupt("Invalid job revision.")
	}
	job.Revision = revision
	if Path(value, "state") != job.State() {
		return CronJob{}, cronCorrupt("Job state disagrees with its owner/pause.")
	}
	return job, job.validate()
}

func (j *CronJob) validate() *SquadError {
	if j.RoomID == "" || j.OwnerID != nil && *j.OwnerID == "" || j.Revision == 0 || j.OwnerID == nil && j.Pause == nil || j.Pause != nil && j.Pause.By == "" {
		return cronCorrupt("Invalid job ownership/revision.")
	}
	if len(j.Message) > 1048576 {
		return cronCorrupt("Job messages are at most 1 MiB of UTF-8.")
	}
	return nil
}
