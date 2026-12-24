package ops

import (
	"slices"
	"strconv"
	"strings"
)

// Core's public job list as display rows (cron_service/rows.rs): one
// bounded view:"jobs" read, no per-job read.

const (
	cronRowsPage  = 64
	cronRowsPages = 4
	// cronRecentRuns: Core lists at most this many recent runs.
	cronRecentRuns = 5
)

type cronJobState uint8

const (
	cronJobReady cronJobState = iota
	// cronJobHeld: the owner's routine holds runs, or a slot waits.
	cronJobHeld
	cronJobPaused
	cronJobNoOwner
)

// cronHold is why a held job waits: the routine's source and when it ends.
type cronHold struct {
	kind    string
	planID  *string
	untilMS *uint64
}

type cronLastRun struct {
	atMS uint64
	// acceptance is Core's word: queued, recipient_unavailable,
	// route_restricted or held_for_person.
	acceptance string
	check      *cronCheckRun
	// failed is the code of a start that Core never accepted.
	failed string
}

// cronCheckRun is what a check found. Only some check runs send a message, so
// acceptance may be empty.
type cronCheckRun struct {
	outcome, summary, code string
	used                   string // what an evaluator used; empty when none ran
}

// checkUsage states tokens only when they were reported. An unknown cost is
// never shown as 0.
func checkUsage(evaluator any) string {
	if started, _ := Bool(Path(evaluator, "started")); !started {
		return ""
	}
	words := "cost unknown"
	if usd, ok := Path(evaluator, "costUsd").(Number); ok {
		if value, err := strconv.ParseFloat(string(usd), 64); err == nil {
			words = "$" + strconv.FormatFloat(value, 'f', -1, 64)
		}
	}
	in, ok1 := U64(Path(evaluator, "inputTokens"))
	out, ok2 := U64(Path(evaluator, "outputTokens"))
	if ok1 && ok2 {
		words = sourceTokens(in) + " in  ·  " + sourceTokens(out) + " out  ·  " + words
	}
	return words
}

// checkEvaluator names who judges a check, or none for a script alone.
func checkEvaluator(evaluator any) string {
	name, ok := Str(Path(evaluator, "name"))
	if !ok {
		return "none"
	}
	for _, key := range []string{"model", "effort"} {
		if value, _ := Str(Path(evaluator, key)); value != "" {
			name += " · " + value
		}
	}
	return singleLine(name)
}

func readCronLastRun(run any) (cronLastRun, bool) {
	at, ok1 := U64(Path(run, "recordedAtMs"))
	acceptance, ok2 := Str(Path(run, "acceptance"))
	read := cronLastRun{atMS: at, acceptance: acceptance}
	if outcome, ok := Str(Path(run, "check", "outcome")); ok {
		summary, _ := Str(Path(run, "check", "summary"))
		code, _ := Str(Path(run, "check", "errorCode"))
		read.check, ok2 = &cronCheckRun{outcome, summary, code, checkUsage(Path(run, "check", "evaluator"))}, true
	}
	return read, ok1 && ok2
}

type cronFailure struct {
	slotMS        uint64
	code, message string
	// retried: the slot was held before, so the clock tries it again each minute.
	retried bool
}

type cronJobRow struct {
	jobID, displayID string
	revision         uint64
	roomID           *string
	// key is the Ops selector writes use; nil for a job made with tmt orch
	// job, which stays read-only here.
	key                       *JobKey
	ownerID, ownerName, title *string
	messagePreview, schedule  string
	state                     cronJobState
	pausedBy                  *string
	hold                      *cronHold
	nextRunMS                 *uint64
	// recentRuns: up to the 5 newest, newest first.
	// The latest failed start is one more entry.
	recentRuns []cronLastRun
	// failure is the latest failed start while no later run was accepted.
	failure *cronFailure
	// approved is nil for a message job.
	approved *bool
	// approvalOff: the user lets every check run, also without an approval.
	approvalOff bool
	// evaluator and lateMS belong to a check. lateMS is a passed slot that has not
	// run yet: the minute had no room for it, or no clock runs.
	evaluator string
	lateMS    *uint64
}

// lastCheck is the newest result of a check job.
func (j cronJobRow) lastCheck() *cronCheckRun {
	if len(j.recentRuns) == 0 {
		return nil
	}
	return j.recentRuns[0].check
}

// needsApproval says that a check does not run until the user approves it.
func (j cronJobRow) needsApproval() bool {
	return j.approved != nil && !*j.approved && !j.approvalOff
}

// name is the title, else the message's first line.
func (j cronJobRow) name() string {
	if j.title != nil && strings.TrimSpace(*j.title) != "" {
		return *j.title
	}
	first, _, _ := strings.Cut(j.messagePreview, "\n")
	return strings.TrimSuffix(first, "\r")
}

// nextMS is when it runs next: a held job's is when its hold ends.
func (j cronJobRow) nextMS() *uint64 {
	switch {
	case j.state == cronJobHeld && j.hold != nil:
		if j.hold.untilMS != nil {
			return j.hold.untilMS
		}
		return j.nextRunMS
	case j.state == cronJobPaused || j.state == cronJobNoOwner:
		return nil
	}
	return j.nextRunMS
}

func orchOptText(v any) *string {
	if text, ok := Str(v); ok {
		return &text
	}
	return nil
}

func readCronJobRow(row any) (cronJobRow, bool) {
	var job cronJobRow
	id, ok := Str(Path(row, "jobId"))
	if !ok {
		return job, false
	}
	job.jobID = id
	legacy := Path(row, "legacy")
	room, roomOK := Str(Path(legacy, "roomId"))
	number, numberOK := U64(Path(legacy, "cronId"))
	switch {
	case roomOK && numberOK:
		job.key = &JobKey{RoomID: room, ID: "c" + strconv.FormatUint(number, 10)}
	case legacy != nil:
		return job, false
	}
	switch state, _ := Str(Path(row, "state")); state {
	case "on":
		job.state = cronJobReady
	case "held":
		job.state = cronJobHeld
	case "paused":
		job.state = cronJobPaused
	case "no_owner":
		job.state = cronJobNoOwner
	default:
		return job, false
	}
	if job.state == cronJobHeld {
		source := Path(row, "routine", "source")
		kind, ok := Str(Path(source, "kind"))
		if !ok {
			kind = "base"
		}
		job.hold = &cronHold{kind: kind, planID: orchOptText(Path(source, "planId"))}
		if until, ok := U64(Path(source, "slot", "endMs")); ok {
			job.hold.untilMS = &until
		}
	}
	schedule, err := CronScheduleFromDocument(Path(row, "schedule"))
	if err != nil {
		return job, false
	}
	display, ok1 := Str(Path(row, "displayId"))
	revision, ok2 := U64(Path(row, "revision"))
	if !ok1 || !ok2 {
		return job, false
	}
	target := Path(row, "target")
	job.displayID, job.revision, job.schedule = display, revision, ScheduleText(schedule)
	job.roomID, job.ownerID, job.ownerName = orchOptText(Path(target, "squadRoomId")), orchOptText(Path(target, "identityId")), orchOptText(Path(target, "identityName"))
	job.title, job.pausedBy = orchOptText(Path(row, "title")), orchOptText(Path(row, "manualPause", "by"))
	if kind, _ := Str(Path(row, "kind")); kind == "check" {
		approved, _ := Path(row, "approved").(bool)
		job.approved, job.evaluator = &approved, checkEvaluator(Path(row, "evaluator"))
		if late, ok := U64(Path(row, "lateAtMs")); ok {
			job.lateMS = &late
		}
	}
	if preview, ok := Str(Path(row, "messagePreview")); ok {
		job.messagePreview = preview
	}
	if next, ok := U64(Path(row, "nextRunAtMs")); ok {
		job.nextRunMS = &next
	}
	if runs, ok := Arr(Path(row, "recentRuns")); ok {
		for _, run := range runs[:min(len(runs), cronRecentRuns)] {
			if read, ok := readCronLastRun(run); ok {
				job.recentRuns = append(job.recentRuns, read)
			}
		}
	} else if read, ok := readCronLastRun(Path(row, "lastRun")); ok {
		job.recentRuns = []cronLastRun{read}
	}
	job.addFailure(Path(row, "lastFailure"))
	if held, ok := U64(Path(row, "heldSlot", "atMs")); ok && job.state == cronJobHeld && job.failure != nil {
		routine, _ := Str(Path(row, "routine", "value"))
		job.failure.retried = held == job.failure.slotMS && routine != "hold"
	}
	return job, true
}

// addFailure puts the latest failed start among the attempts. Core says whether
// it is current; the times only order it among older runs.
func (j *cronJobRow) addFailure(failure any) {
	code, ok1 := Str(Path(failure, "code"))
	at, ok2 := U64(Path(failure, "recordedAtMs"))
	if !ok1 || !ok2 {
		return
	}
	place := 0
	if current, _ := Bool(Path(failure, "current")); current {
		message, _ := Str(Path(failure, "message"))
		j.failure = &cronFailure{slotMS: at, code: code, message: message}
		if slot, ok := U64(Path(failure, "slotMs")); ok {
			j.failure.slotMS = slot
		}
	} else {
		for place < len(j.recentRuns) && j.recentRuns[place].atMS > at {
			place++
		}
	}
	j.recentRuns = slices.Insert(j.recentRuns, place, cronLastRun{atMS: at, failed: code})
}

type cronJobRows struct {
	rows []cronJobRow
	// more: more jobs exist than the bounded read covers.
	more bool
	// approvalOff: the setting itself, also while no check job is listed.
	approvalOff bool
}

// count is the one count of jobs in a state, for every page.
func (r *cronJobRows) count(state cronJobState) int {
	n := 0
	for _, row := range r.rows {
		if row.state == state {
			n++
		}
	}
	return n
}

// readCronJobRows lists every job through Core's public API, in pages. An
// older Core without the view refuses it: nil, not an error.
func readCronJobRows(api func(operation string, input any) (any, *SquadError)) (*cronJobRows, string) {
	rows := &cronJobRows{}
	var cursor any
	for page := range cronRowsPages {
		value, err := api("orchestration.read", Obj("view", "jobs", "limit", Num(cronRowsPage), "cursor", cursor))
		if err != nil {
			if page == 0 && err.Code == "ORCH_INPUT_INVALID" {
				return nil, ""
			}
			return nil, err.Message
		}
		// Only an explicit false: an older Core has no such setting.
		required, stated := Bool(Path(value, "approvalRequired"))
		rows.approvalOff = stated && !required
		jobs, ok := Arr(Path(value, "jobs"))
		if !ok {
			return nil, "Invalid Core job list."
		}
		for _, row := range jobs {
			job, ok := readCronJobRow(row)
			if !ok {
				return nil, "Invalid Core job row."
			}
			job.approvalOff = job.approved != nil && rows.approvalOff
			rows.rows = append(rows.rows, job)
		}
		cursor = Path(value, "nextCursor")
		if cursor == nil {
			return rows, ""
		}
	}
	rows.more = true
	return rows, ""
}
