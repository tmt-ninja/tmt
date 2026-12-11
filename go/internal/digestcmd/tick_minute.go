package digestcmd

import (
	"context"
	"time"
)

const minuteMillis = 60_000
const observationMillis = 1000

type tickMoment struct {
	wall    uint64
	elapsed uint64
}

type tickMinute struct {
	wallEnd    uint64
	elapsedEnd uint64
}

func newTickMinute(at tickMoment, until uint64) tickMinute {
	budget := min(minuteMillis-at.wall%minuteMillis, subtract(until, at.wall))
	return tickMinute{wallEnd: at.wall + budget, elapsedEnd: at.elapsed + budget}
}

func (m tickMinute) active(at tickMoment) bool {
	return at.wall < m.wallEnd && at.elapsed < m.elapsedEnd
}

type receivingMode struct {
	kind       string
	intervalMs uint64
}

type tickObservation struct {
	id            string
	mode          receivingMode
	heldCount     uint64
	oldestHeldAt  *uint64
	flushCount    uint64
	autoMaxCount  uint64
	autoMaxWaitMs uint64
}

func (row tickObservation) deadline(now uint64) (uint64, bool) {
	if row.heldCount == 0 || row.mode.kind != "batch" {
		return 0, false
	}
	if row.heldCount >= row.flushCount {
		return now, true
	}
	if row.oldestHeldAt == nil {
		return 0, false
	}
	return *row.oldestHeldAt + row.mode.intervalMs, true
}

func (row tickObservation) rule(now uint64) string {
	if row.heldCount == 0 {
		return ""
	}
	switch row.mode.kind {
	case "auto":
		if row.heldCount >= row.autoMaxCount ||
			row.oldestHeldAt != nil && subtract(now, *row.oldestHeldAt) >= row.autoMaxWaitMs {
			return "auto_cap"
		}
		return "auto_hold"
	case "direct":
		return "off"
	case "urgent":
		return "urgent"
	case "batch":
		when, known := row.deadline(now)
		switch {
		case !known:
			return ""
		case when > now:
			return "not_due"
		case row.heldCount >= row.flushCount:
			return "flush_count"
		default:
			return "interval_deadline"
		}
	default:
		return ""
	}
}

type minuteObserver interface {
	observe(context.Context) ([]tickObservation, *operationError)
	deliverIfCurrent(context.Context, string) *operationError
	notDue(context.Context, tickObservation)
}

type minuteClock struct {
	now  func() tickMoment
	wait func(context.Context, time.Duration)
}

func runTickMinute(ctx context.Context, clock minuteClock, minute tickMinute, port minuteObserver) *operationError {
	for entry := clock.now(); ctx.Err() == nil && minute.active(entry); entry = clock.now() {
		rows, failure := port.observe(ctx)
		if failure != nil {
			return failure
		}
		next := min(minute.wallEnd, entry.wall+observationMillis)
		for _, row := range rows {
			now := clock.now()
			if ctx.Err() != nil || !minute.active(now) {
				return nil
			}
			if deadline, known := row.deadline(now.wall); known {
				if deadline <= now.wall {
					if failure := port.deliverIfCurrent(ctx, row.id); failure != nil {
						return failure
					}
				} else {
					port.notDue(ctx, row)
					next = min(next, deadline)
				}
			}
		}
		now := clock.now()
		delay := min(subtract(next, now.wall), subtract(minute.elapsedEnd, now.elapsed))
		if delay > 0 {
			clock.wait(ctx, time.Duration(delay)*time.Millisecond)
		}
	}
	return nil
}

func subtract(left, right uint64) uint64 {
	if right > left {
		return 0
	}
	return left - right
}
