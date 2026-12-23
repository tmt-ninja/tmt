package tick

import (
	"errors"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/core"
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
	after, err := w.Observe(now)
	report := JobPassReport{Complete: true, Failures: []jobFailure{}}
	if err != nil {
		return report, err
	}
	var cursor uint64
	for port.ready() {
		jobs, next, err := port.page(cursor, now)
		if err != nil {
			return report, err
		}
		for _, entry := range jobs {
			if err := w.runJobSlots(after, now, entry, port, &report); err != nil {
				return report, err
			}
		}
		if !port.ready() {
			break
		}
		if next == nil {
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

func (w *Window) runJobSlots(after int64, now uint64, entry tickJob, port jobPassPort, report *JobPassReport) error {
	job := entry.job
	if job.Check != nil {
		return nil // the check lane runs it
	}
	_, failedThisMinute := w.failed[job.ID]
	if job.Pause != nil || !job.OwnerAvailable || failedThisMinute || !port.ready() {
		return nil
	}
	if job.Pending != nil {
		if entry.routineHold {
			return nil
		}
		admission, err := port.wakeAdmissionMs()
		if err != nil {
			return err
		}
		if now >= admission {
			w.runSlot(job, job.Pending.SlotMs, port, report)
		}
		return nil
	}
	calendar, failure := orchestration.JobCalendar(job.Schedule)
	if failure != nil {
		return ErrInvalid
	}
	for port.ready() {
		slot, exists, err := calendar.NextAfter(after)
		if err != nil {
			return ErrInvalid
		}
		if !exists || slot > int64(now) {
			break
		}
		if slot <= after {
			return ErrInvalid
		}
		after = slot
		if !w.runSlot(job, slot, port, report) || entry.routineHold {
			break
		}
	}
	return nil
}

func (w *Window) runSlot(job core.OrchJob, slot int64, port jobPassPort, report *JobPassReport) bool {
	if !port.ready() {
		report.Complete = false
		return false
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
				return true
			}
		case core.OrchJobRunHeld:
			report.Held++
			return false
		case core.OrchJobRunWaiting:
			report.Waiting++
			return false
		case core.OrchJobRunPaused:
			return false
		}
	}
	report.Complete = false
	if w.failed == nil {
		w.failed = make(map[string]struct{})
	}
	w.failed[job.ID] = struct{}{}
	// Without the lease or the schema this clock may not write, and a stopped
	// clock did not start the slot.
	stored := !errors.Is(err, ErrLeaseLost) && !errors.Is(err, errSchemaChanged) && !errors.Is(err, errStopped) &&
		port.recordFailure(job, slot, code, jobFailureMessage(code, err))
	if len(report.Failures) == 32 {
		report.OmittedFailures++
		return false
	}
	recorded := slot
	if job.Pending != nil {
		recorded = job.Pending.SlotMs
	}
	report.Failures = append(report.Failures, jobFailure{job.ID, slot, core.OrchJobOperationID(job, recorded), code, stored})
	return false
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
