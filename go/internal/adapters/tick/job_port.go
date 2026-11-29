package tick

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var (
	errSchemaChanged  = errors.New("Storage was upgraded; start a clock with the current build.")
	errStopped        = errors.New("The clock stopped before starting another call.")
	errJobProtocol    = errors.New("The clock received an invalid API response; inspect the recorded operation before retrying.")
	errJobUnconfirmed = errors.New("Clock call could not be confirmed.")
)

// ScheduledJobs supplies the live clock's fences and canonical API executable.
type ScheduledJobs struct {
	Storage       ports.OrchReader
	Lease         *Lease
	SchemaVersion uint64
	Runner        ports.Process
	Executable    string
	Env           []string
}

// RunScheduledJobs scans one observation interval within the admitted minute.
// The caller retains the same Window and Lease across passes until that minute ends.
func (w *Window) RunScheduledJobs(ctx context.Context, jobs ScheduledJobs, now uint64, boundary time.Time, boundaryMs uint64) (JobPassReport, error) {
	return w.runJobs(now, clockJobPort{ScheduledJobs: jobs, ctx: ctx, boundary: boundary, boundaryMs: boundaryMs})
}

type clockJobPort struct {
	ScheduledJobs
	ctx        context.Context
	boundary   time.Time
	boundaryMs uint64
}

var _ jobPassPort = clockJobPort{}

func (p clockJobPort) current() error {
	if err := p.Lease.Verify(); err != nil {
		return err
	}
	schema, err := p.Storage.SchemaVersion(p.ctx)
	if err != nil {
		return err
	}
	if schema != p.SchemaVersion {
		return errSchemaChanged
	}
	return nil
}

func (p clockJobPort) ready() bool {
	now := time.Now()
	return p.ctx.Err() == nil && now.Before(p.boundary) && now.UnixMilli() < int64(p.boundaryMs)
}

func (p clockJobPort) page(after, now uint64) ([]tickJob, *uint64, error) {
	if err := p.current(); err != nil {
		return nil, nil, err
	}
	page, err := p.Storage.ReadJobs(p.ctx, core.OrchJobQuery{AfterNumber: after, Limit: 128, NowMs: now})
	if err != nil {
		return nil, nil, err
	}
	calendar, err := orchestration.LoadCalendar(page.Policy.TimeZone)
	if err != nil {
		return nil, nil, err
	}
	jobs := make([]tickJob, 0, len(page.Items))
	for _, job := range page.Items {
		row := tickJob{job: job}
		if job.OwnerAvailable {
			if job.OwnerID == nil {
				return nil, nil, ErrInvalid
			}
			effective, err := core.ResolveOrchEffective(page.Policy, *job.OwnerID, now, calendar)
			if err != nil {
				return nil, nil, err
			}
			row.routineHold = effective.Routine.Value == core.OrchRoutineHold
		}
		jobs = append(jobs, row)
	}
	return jobs, page.NextAfter, nil
}

func (p clockJobPort) wakeAdmissionMs() (uint64, error) {
	return p.Storage.WakeAdmissionMs(p.ctx)
}

func (p clockJobPort) run(job core.OrchJob, slot int64) (orchestration.JobRunView, error) {
	if err := p.current(); err != nil {
		return orchestration.JobRunView{}, err
	}
	if !p.ready() {
		return orchestration.JobRunView{}, errStopped
	}
	request := struct {
		Version    uint8                       `json:"version"`
		Operation  string                      `json:"operation"`
		Originator string                      `json:"originator"`
		Input      orchestration.JobRunRequest `json:"input"`
	}{1, "orchestration.job.run", "anonymous", orchestration.JobRunRequest{JobID: job.ID, Revision: job.Revision, SlotMs: slot}}
	input, err := json.Marshal(request)
	if err != nil {
		return orchestration.JobRunView{}, errJobProtocol
	}
	output, err := p.Runner.Run(p.ctx, ports.ProcessSpec{
		Path: p.Executable, Args: []string{"api"}, Env: p.Env, Stdin: input,
		Timeout: 15 * time.Second, MaxOut: 1024 * 1024,
	})
	if err != nil || output.Truncated {
		return orchestration.JobRunView{}, errJobUnconfirmed
	}
	return decodeJobChild(job.ID, output)
}

func decodeJobChild(jobID string, output ports.Bounded) (orchestration.JobRunView, error) {
	if output.ExitCode != 0 {
		var refusal struct {
			Error *struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal(output.Stdout, &refusal); err == nil && refusal.Error != nil {
			return orchestration.JobRunView{}, &core.RequestFailure{Code: refusal.Error.Code}
		}
		return orchestration.JobRunView{}, errJobUnconfirmed
	}
	var result orchestration.JobRunView
	if err := json.Unmarshal(output.Stdout, &result); err != nil || result.SchemaVersion != 1 || result.JobID != jobID {
		return orchestration.JobRunView{}, errJobProtocol
	}
	return result, nil
}
