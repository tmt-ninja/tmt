package tick

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

// CheckLane runs check jobs for the clock in this process: a child command
// could be killed and leave a probe's own process group behind.
type CheckLane interface {
	// LastSlot is the newest slot this revision ran, skipped or missed.
	LastSlot(ctx context.Context, jobID string, revision uint64) (*int64, error)
	Miss(ctx context.Context, jobID string, revision uint64, from, through int64) error
	// Interrupt settles runs whose process is gone.
	Interrupt(ctx context.Context) error
	// Run claims, runs and settles one slot. result is nil when nothing ran.
	Run(ctx context.Context, in core.CheckClaimInput) (result *core.CheckResult, err error)
}

// CheckPassReport counts the checks one minute ran.
type CheckPassReport struct {
	OK       uint64 `json:"ok"`
	Alerts   uint64 `json:"alerts"`
	Errors   uint64 `json:"errors"`
	Deferred uint64 `json:"deferred"` // no time left in this minute
	Complete bool   `json:"complete"`
	Code     string `json:"code,omitempty"` // the last job that could not be handled
}

// checkPass holds what one clock remembers about checks that never ran.
type checkPass struct {
	lane CheckLane
	page func(ctx context.Context, after, now uint64) ([]tickJob, *uint64, error)
	// verify proves that this clock still owns the lease and the schema.
	verify func(context.Context) error
	seen   map[checkRevision]int64
	// missed is the last time without a pass: no clock ran, or the computer slept.
	missed missedRange
	last   int64 // the last pass
}

// missedRange ends when the passes began again; from is 0 without a gap.
type missedRange struct{ from, through int64 }

type checkRevision struct {
	id       string
	revision uint64
}

type dueCheck struct {
	job    core.OrchJob
	slot   int64
	missed *int64
}

func (d dueCheck) waitingSince() int64 {
	if d.missed != nil {
		return *d.missed
	}
	return d.slot
}

// run starts the checks that are due, the longest waiting first and one at a
// time. A check starts only when all its timeouts end before the minute does;
// one that does not fit waits for the next minute.
func (p *checkPass) run(ctx context.Context, now uint64, remaining func() time.Duration) (CheckPassReport, error) {
	report := CheckPassReport{Complete: true}
	if p.last != 0 && int64(now)-p.last > core.OrchJobObservationMs {
		// A check that the last pass left for later counts too.
		p.missed = missedRange{from: p.last - core.OrchJobObservationMs, through: int64(now)}
	}
	p.last = int64(now)
	fail := func(err error) error {
		if errors.Is(err, ErrLeaseLost) || errors.Is(err, errSchemaChanged) {
			return err
		}
		report.Complete, report.Code = false, jobFailureCode(err)
		return nil
	}
	if err := p.verify(ctx); err != nil {
		return report, err
	}
	if err := p.lane.Interrupt(ctx); err != nil {
		if err := fail(err); err != nil {
			return report, err
		}
	}
	var due []dueCheck
	seen := make(map[checkRevision]int64)
	for cursor := uint64(0); ; {
		jobs, next, err := p.page(ctx, cursor, now)
		if err != nil {
			return report, err
		}
		for _, entry := range jobs {
			if entry.job.Check == nil {
				continue
			}
			item, err := p.due(ctx, entry, now, seen)
			if err != nil {
				if err := fail(err); err != nil {
					return report, err
				}
			} else if item != nil {
				due = append(due, *item)
			}
		}
		if next == nil {
			break
		}
		if *next <= cursor {
			return report, ErrInvalid
		}
		cursor = *next
	}
	p.seen = seen
	// By the oldest slot that never ran: by the newest, long checks that are due
	// every minute would always tie, and the first would starve the others.
	slices.SortStableFunc(due, func(a, b dueCheck) int { return cmp.Compare(a.waitingSince(), b.waitingSince()) })
	for _, item := range due {
		if ctx.Err() != nil || remaining() < time.Duration(item.job.Check.LimitMs())*time.Millisecond {
			report.Deferred++
			continue
		}
		if err := p.verify(ctx); err != nil {
			return report, err
		}
		result, err := p.lane.Run(ctx, core.CheckClaimInput{JobID: item.job.ID, Revision: item.job.Revision, SlotMs: item.slot, MissedFromMs: item.missed})
		if err != nil {
			if err := fail(err); err != nil {
				return report, err
			}
			continue
		}
		if result == nil {
			continue
		}
		switch result.Status {
		case core.CheckOK:
			report.OK++
		case core.CheckAlert:
			report.Alerts++
		default:
			report.Errors++
		}
	}
	return report, nil
}

// due finds the newest slot of a job that may still run. Older slots that never
// ran are one missed range. A revision without runs starts at the minute before
// this clock first saw it, as message jobs do. Slots that pass while the owner
// is on hold wait, and become that range when the hold ends.
func (p *checkPass) due(ctx context.Context, entry tickJob, now uint64, seen map[checkRevision]int64) (*dueCheck, error) {
	job := entry.job
	key := checkRevision{job.ID, job.Revision}
	first, known := p.seen[key]
	if !known {
		first = int64(now) - minuteMillis
		if p.missed.from != 0 {
			first = min(first, p.missed.from)
			if job.ChangedMs != nil {
				first = max(first, min(*job.ChangedMs, int64(now)-minuteMillis))
			}
		}
	}
	seen[key] = first
	if job.Pause != nil || !job.OwnerAvailable {
		// Slots of a paused job are not due, so they are not missed.
		seen[key] = int64(now)
		return nil, nil
	}
	last, err := p.lane.LastSlot(ctx, job.ID, job.Revision)
	if err != nil {
		return nil, err
	}
	if last != nil && !known {
		// Remember where history ends, also when this minute cannot run it.
		first = *last
		seen[key] = first
	}
	if entry.routineHold {
		return nil, nil
	}
	base := first
	if last != nil {
		base = max(base, *last)
	}
	calendar, failure := orchestration.JobCalendar(job.Schedule)
	if failure != nil {
		return nil, ErrInvalid
	}
	next := func(after int64) (*int64, error) {
		slot, exists, err := calendar.NextAfter(after)
		if err != nil || exists && slot <= after {
			return nil, ErrInvalid
		}
		if !exists || slot > int64(now) {
			return nil, nil
		}
		return &slot, nil
	}
	oldest, err := next(base)
	if err != nil || oldest == nil {
		return nil, err
	}
	// The window keeps this walk short after a long stop.
	floor := int64(now) - core.OrchJobObservationMs
	newest := oldest
	if *oldest <= floor {
		if newest, err = next(floor); err != nil {
			return nil, err
		}
	}
	for newest != nil {
		later, err := next(*newest)
		if err != nil {
			return nil, err
		}
		if later == nil {
			break
		}
		newest = later
	}
	if newest == nil && p.missed.from != 0 {
		// Nobody could run it, so its last time runs once now.
		slot, exists, err := newestMissed(calendar, job, max(base, p.missed.from), p.missed.through)
		if err != nil {
			return nil, ErrInvalid
		}
		if exists {
			newest = &slot
		}
	}
	if newest == nil {
		return nil, p.lane.Miss(ctx, job.ID, job.Revision, *oldest, floor)
	}
	item := &dueCheck{job: job, slot: *newest}
	if *oldest < *newest {
		item.missed = oldest
	}
	return item, nil
}
