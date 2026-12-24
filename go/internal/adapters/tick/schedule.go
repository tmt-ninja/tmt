package tick

import (
	"errors"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/jobcalendar"
)

type tickJob struct {
	job         core.OrchJob
	routineHold bool
}

type jobPassPort interface {
	ready() bool
	page(after, now uint64) ([]tickJob, *uint64, error)
	wakeAdmissionMs() (uint64, error)
	run(core.OrchJob, int64) (orchestration.JobRunView, error)
	// recordFailure keeps a failed start where readers of the job find it.
	recordFailure(job core.OrchJob, slot int64, code, message string) bool
}

// JobPassReport describes the accepted, deferred and unconfirmed work in one scan.
type JobPassReport struct {
	Accepted        uint64       `json:"accepted"`
	Recovered       uint64       `json:"recovered"`
	Held            uint64       `json:"held"`
	Waiting         uint64       `json:"waiting"`
	Failures        []jobFailure `json:"failures"`
	OmittedFailures uint64       `json:"omittedFailures"`
	Complete        bool         `json:"complete"`
}

type jobFailure struct {
	JobID       string                   `json:"jobId"`
	SlotMs      int64                    `json:"slotMs"`
	OperationID core.DispatchOperationID `json:"operationId"`
	Code        string                   `json:"code"`
	Recorded    bool                     `json:"recorded"` // the job read shows it
}

func (r *JobPassReport) merge(part JobPassReport) {
	r.Accepted += part.Accepted
	r.Recovered += part.Recovered
	r.Held += part.Held
	r.Waiting += part.Waiting
	r.Complete = r.Complete && part.Complete
	retained := min(len(part.Failures), 32-len(r.Failures))
	r.Failures = append(r.Failures, part.Failures[:retained]...)
	r.OmittedFailures += part.OmittedFailures + uint64(len(part.Failures)-retained)
}

func (w *Window) runJobs(now uint64, port jobPassPort) (JobPassReport, error) {
	report := JobPassReport{Complete: true, Failures: []jobFailure{}}
	if err := w.Observe(now); err != nil {
		return report, err
	}
	var cursor uint64
	for port.ready() {
		jobs, next, err := port.page(cursor, now)
		if err != nil {
			return report, err
		}
		for _, entry := range jobs {
			after, waits := w.from(entry.job.ID)
			if !waits {
				continue
			}
			through, err := w.runJobSlots(after, now, entry, port, &report)
			if err != nil {
				return report, err
			}
			w.looked[entry.job.ID] = through
		}
		if !port.ready() {
			break
		}
		if next == nil {
			w.endRound()
			return report, nil
		}
		if *next <= cursor {
			return report, ErrInvalid
		}
		cursor = *next
	}
	report.Complete = false
	return report, nil
}

// runJobSlots runs the times of a job that passed since after, and returns until
// when they are handled: a time that this pass did not reach stays due.
func (w *Window) runJobSlots(after int64, now uint64, entry tickJob, port jobPassPort, report *JobPassReport) (int64, error) {
	job, through := entry.job, int64(now)
	if job.Check != nil {
		return through, nil // the check lane runs it
	}
	_, failedThisMinute := w.failed[job.ID]
	if job.Pause != nil || !job.OwnerAvailable || failedThisMinute {
		return through, nil
	}
	if !port.ready() {
		return after, nil
	}
	if job.Pending != nil {
		if entry.routineHold {
			return through, nil
		}
		admission, err := port.wakeAdmissionMs()
		if err != nil {
			return after, err
		}
		if now >= admission {
			w.runSlot(job, job.Pending.SlotMs, port, report)
		}
		return through, nil
	}
	calendar, failure := orchestration.JobCalendar(job.Schedule)
	if failure != nil {
		return after, ErrInvalid
	}
	if through-after > minuteMillis {
		// The computer slept, no clock ran, or many jobs were due together. The
		// last time that passed covers all of them.
		slot, exists, err := newestMissed(calendar, job, after, through)
		if err != nil {
			return after, ErrInvalid
		}
		if exists && w.runSlot(job, slot, port, report) == slotNotStarted {
			return after, nil
		}
		if exists || after >= w.first || through-w.first > minuteMillis {
			return through, nil
		}
		// A new clock scans its first minute also for a job that just changed.
		after = w.first
	}
	for {
		slot, exists, err := calendar.NextAfter(after)
		if err != nil {
			return after, ErrInvalid
		}
		if !exists || slot > through {
			return through, nil
		}
		if slot <= after {
			return after, ErrInvalid
		}
		switch w.runSlot(job, slot, port, report) {
		case slotNotStarted:
			return after, nil
		case slotEndsJob:
			return through, nil
		}
		if after = slot; entry.routineHold {
			return through, nil
		}
	}
}

// slotResult is what one time of a job means for its later ones.
type slotResult uint8

const (
	slotAccepted   slotResult = iota
	slotEndsJob               // held, waiting, paused, or failed: the later times do not run
	slotNotStarted            // nothing was sent, so the time stays due
)

// newestMissed is the newest time of a job after from. The job must have been as
// it is now at that time.
func newestMissed(calendar *jobcalendar.Schedule, job core.OrchJob, from, through int64) (int64, bool, error) {
	if job.ChangedMs != nil {
		from = max(from, *job.ChangedMs)
	}
	if from >= through {
		return 0, false, nil
	}
	return calendar.NewestBetween(from, through)
}

func (w *Window) runSlot(job core.OrchJob, slot int64, port jobPassPort, report *JobPassReport) slotResult {
	if !port.ready() {
		report.Complete = false
		return slotNotStarted
	}
	result, err := port.run(job, slot)
	code := "TICK_PROTOCOL_INVALID"
	if err != nil {
		code = jobFailureCode(err)
	} else {
		switch result.Outcome {
		case core.OrchJobRunAccepted:
			if result.Created != nil {
				if *result.Created {
					report.Accepted++
				} else {
					report.Recovered++
				}
				return slotAccepted
			}
		case core.OrchJobRunHeld:
			report.Held++
			return slotEndsJob
		case core.OrchJobRunWaiting:
			report.Waiting++
			return slotEndsJob
		case core.OrchJobRunPaused:
			return slotEndsJob
		}
	}
	report.Complete = false
	if w.failed == nil {
		w.failed = make(map[string]struct{})
	}
	w.failed[job.ID] = struct{}{}
	// Without the lease or the schema this clock may not write, and a stopped
	// clock did not start the slot.
	outcome := slotEndsJob
	if errors.Is(err, ErrLeaseLost) || errors.Is(err, errSchemaChanged) || errors.Is(err, errStopped) {
		outcome = slotNotStarted
	}
	stored := outcome == slotEndsJob && port.recordFailure(job, slot, code, jobFailureMessage(code, err))
	if len(report.Failures) == 32 {
		report.OmittedFailures++
		return outcome
	}
	recorded := slot
	if job.Pending != nil {
		recorded = job.Pending.SlotMs
	}
	report.Failures = append(report.Failures, jobFailure{job.ID, slot, core.OrchJobOperationID(job, recorded), code, stored})
	return outcome
}

func jobFailureCode(err error) string {
	var failure *core.RequestFailure
	switch {
	case errors.Is(err, ErrLeaseLost):
		return "TICK_LEASE_LOST"
	case errors.Is(err, errSchemaChanged):
		return "TICK_SCHEMA_CHANGED"
	case errors.Is(err, errStopped):
		return "TICK_STOPPED"
	case errors.Is(err, errJobProtocol):
		return "TICK_PROTOCOL_INVALID"
	case errors.As(err, &failure):
		if failure.Code != "" && len(failure.Code) <= 64 && strings.IndexFunc(failure.Code, func(r rune) bool {
			return !(r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_')
		}) == -1 {
			return failure.Code
		}
		return "TICK_PROTOCOL_INVALID"
	default:
		return "TICK_CALL_UNCONFIRMED"
	}
}

// jobFailureMessage is the text of a recorded failure. An unexpected error keeps
// its own text out: it can hold paths.
func jobFailureMessage(code string, err error) string {
	var failure *core.RequestFailure
	switch {
	case code == "TICK_PROTOCOL_INVALID":
		return errJobProtocol.Error()
	case errors.As(err, &failure):
		return failure.Message
	default:
		return errJobUnconfirmed.Error()
	}
}
