package tick

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

type fakeCheckLane struct {
	last        map[string]int64
	missed      [][2]int64
	runs        []core.CheckClaimInput
	interrupted int
	status      core.CheckStatus
	err         error
}

func (l *fakeCheckLane) LastSlot(_ context.Context, id string, _ uint64) (*int64, error) {
	if slot, ok := l.last[id]; ok {
		return &slot, nil
	}
	return nil, nil
}

func (l *fakeCheckLane) Miss(_ context.Context, id string, _ uint64, from, through int64) error {
	l.missed, l.last[id] = append(l.missed, [2]int64{from, through}), through
	return nil
}

func (l *fakeCheckLane) Interrupt(context.Context) error { l.interrupted++; return nil }

func (l *fakeCheckLane) Run(_ context.Context, in core.CheckClaimInput) (*core.CheckResult, error) {
	l.runs = append(l.runs, in)
	if l.err != nil {
		return nil, l.err
	}
	l.last[in.JobID] = in.SlotMs
	return &core.CheckResult{Status: l.status}, nil
}

func newCheckPass(jobs ...tickJob) (*fakeCheckLane, *checkPass) {
	lane := &fakeCheckLane{last: map[string]int64{}, status: core.CheckOK}
	return lane, &checkPass{lane: lane, verify: func(context.Context) error { return nil },
		page: func(context.Context, uint64, uint64) ([]tickJob, *uint64, error) { return jobs, nil, nil }}
}

func checkJob(id string, seconds int64) tickJob {
	return tickJob{job: core.OrchJob{ID: id, Revision: 1, OwnerAvailable: true,
		Schedule: core.OrchJobSchedule{Kind: core.OrchJobEvery, Zone: "UTC", Seconds: seconds},
		Check:    &core.JobCheck{Probe: &core.JobCheckProbe{TimeoutMs: 20_000}, Evaluator: &core.JobCheckEvaluator{EvaluatorChoice: core.EvaluatorChoice{Name: "a", Model: "m"}, TimeoutMs: 25_000}}}}
}

func runCheckPass(t *testing.T, pass *checkPass, now uint64, remaining time.Duration) CheckPassReport {
	t.Helper()
	report, err := pass.run(t.Context(), now, func() time.Duration { return remaining })
	if err != nil {
		t.Fatal(err)
	}
	return report
}

const checkMinute = 60_000

func TestCheckPassRunsTheNewestSlotAndRecordsTheRest(t *testing.T) {
	lane, pass := newCheckPass(checkJob("a", 60))
	start := uint64(100 * checkMinute)
	if report := runCheckPass(t, pass, start, time.Minute); report.OK != 1 || lane.runs[0].SlotMs != int64(start) || lane.runs[0].MissedFromMs != nil {
		t.Fatalf("first minute = %+v %+v", report, lane.runs)
	}
	if runCheckPass(t, pass, start+10, time.Minute); len(lane.runs) != 1 {
		t.Fatalf("a slot ran twice: %+v", lane.runs)
	}
	// Three minutes later only the newest slot runs.
	runCheckPass(t, pass, start+3*checkMinute, time.Minute)
	if got := lane.runs[1]; got.SlotMs != int64(start)+3*checkMinute || got.MissedFromMs == nil || *got.MissedFromMs != int64(start)+checkMinute {
		t.Fatalf("late run = %+v", got)
	}
}

func TestCheckPassAfterAStoppedClock(t *testing.T) {
	lane, pass := newCheckPass(checkJob("a", 3600))
	lane.last["a"] = 3_600_000
	now := uint64(5*3_600_000 + 10*checkMinute)
	runCheckPass(t, pass, now, time.Minute)
	if len(lane.runs) != 0 || !slices.Equal(lane.missed, [][2]int64{{2 * 3_600_000, int64(now) - core.OrchJobObservationMs}}) {
		t.Fatalf("runs %+v, missed %v", lane.runs, lane.missed)
	}
	runCheckPass(t, pass, now+checkMinute, time.Minute)
	if len(lane.missed) != 1 {
		t.Fatalf("a range was recorded twice: %v", lane.missed)
	}
}

func TestCheckPassKeepsMissedSlotsWhenTheMinuteIsFull(t *testing.T) {
	lane, pass := newCheckPass(checkJob("a", 60))
	start := int64(100 * checkMinute)
	lane.last["a"] = start - 3*checkMinute
	if report := runCheckPass(t, pass, uint64(start), 56*time.Second); report.Deferred != 1 || len(lane.runs) != 0 {
		t.Fatalf("a check started without room: %+v %+v", report, lane.runs)
	}
	runCheckPass(t, pass, uint64(start+checkMinute), 57*time.Second)
	if len(lane.runs) != 1 || *lane.runs[0].MissedFromMs != start-2*checkMinute {
		t.Fatalf("runs = %+v", lane.runs)
	}
}

func TestCheckPassRunsTheLongestWaitingFirst(t *testing.T) {
	lane, pass := newCheckPass(checkJob("often", 60), checkJob("rare", 180))
	now := uint64(181 * checkMinute) // the rare slot is one minute old
	runCheckPass(t, pass, now-checkMinute, time.Second)
	lane.last["often"] = int64(now) - checkMinute // it had its turn
	runCheckPass(t, pass, now, time.Minute)
	if len(lane.runs) != 2 || lane.runs[0].JobID != "rare" {
		t.Fatalf("order = %+v", lane.runs)
	}
}

// Each minute has room for one long check, and all three are due every minute.
func TestLongChecksTakeTurns(t *testing.T) {
	lane, pass := newCheckPass(checkJob("a", 60), checkJob("b", 60), checkJob("c", 60))
	for minute := range 6 {
		before := len(lane.runs)
		if _, err := pass.run(t.Context(), uint64(100+minute)*checkMinute, func() time.Duration {
			if len(lane.runs) > before {
				return time.Second
			}
			return time.Minute
		}); err != nil {
			t.Fatal(err)
		}
	}
	var order string
	for _, run := range lane.runs {
		order += run.JobID
	}
	if order != "abcabc" {
		t.Fatalf("order = %s", order)
	}
}

func TestCheckPassSkipsJobsThatAreNotDue(t *testing.T) {
	message, paused, ownerless, held := checkJob("message", 60), checkJob("paused", 60), checkJob("ownerless", 60), checkJob("held", 60)
	message.job.Check, paused.job.Pause, ownerless.job.OwnerAvailable, held.routineHold = nil, &core.OrchJobPause{}, false, true
	jobs := []tickJob{message, paused, ownerless, held}
	lane, pass := newCheckPass(jobs...)
	start := uint64(100 * checkMinute)
	runCheckPass(t, pass, start, time.Minute)
	if len(lane.runs) != 0 {
		t.Fatalf("runs = %+v", lane.runs)
	}
	jobs[3].routineHold = false
	runCheckPass(t, pass, start+3*checkMinute, time.Minute)
	if len(lane.runs) != 1 || *lane.runs[0].MissedFromMs != int64(start) || len(lane.missed) != 0 {
		t.Fatalf("after the hold = %+v, %v", lane.runs, lane.missed)
	}
}

// What a hold kept back gets one record when it ends, also after a new clock
// started during the hold, and an old slot does not run any more.
func TestAHoldLeavesOneMissedRecord(t *testing.T) {
	const hour = 60 * checkMinute
	for _, restarted := range []bool{false, true} {
		job := checkJob("a", 3600)
		jobs := []tickJob{job}
		lane, pass := newCheckPass(jobs...)
		runCheckPass(t, pass, 10*hour, time.Minute)
		jobs[0].routineHold = true
		for at := uint64(10*hour + checkMinute); at <= 12*hour+checkMinute; at += checkMinute {
			if restarted && at == 11*hour+checkMinute {
				pass.seen, pass.last = nil, 0
			}
			runCheckPass(t, pass, at, time.Minute)
		}
		if len(lane.runs) != 1 || len(lane.missed) != 0 {
			t.Fatalf("during the hold: runs %+v, missed %v", lane.runs, lane.missed)
		}
		end := int64(12*hour + 30*checkMinute)
		for at := uint64(12*hour + 2*checkMinute); at < uint64(end); at += checkMinute {
			runCheckPass(t, pass, at, time.Minute)
		}
		jobs[0].routineHold = false
		for range 2 {
			runCheckPass(t, pass, uint64(end), time.Minute)
		}
		if len(lane.runs) != 1 || !slices.Equal(lane.missed, [][2]int64{{11 * hour, end - core.OrchJobObservationMs}}) {
			t.Fatalf("restarted %v: runs %+v, missed %v", restarted, lane.runs, lane.missed)
		}
	}
}

func TestCheckPassReportsAndStops(t *testing.T) {
	lane, pass := newCheckPass(checkJob("a", 60), checkJob("b", 60))
	lane.err = &core.RequestFailure{Code: "ORCH_CONFLICT"}
	if report := runCheckPass(t, pass, 100*checkMinute, time.Minute); report.Complete || report.Code != "ORCH_CONFLICT" || len(lane.runs) != 2 || lane.interrupted != 1 {
		t.Fatalf("report = %+v, runs %d", report, len(lane.runs))
	}
	pass.verify = func(context.Context) error { return ErrLeaseLost }
	if _, err := pass.run(t.Context(), 101*checkMinute, func() time.Duration { return time.Minute }); !errors.Is(err, ErrLeaseLost) || len(lane.runs) != 2 {
		t.Fatalf("a clock without its lease ran checks: %v, %d", err, len(lane.runs))
	}
}

func TestMessagePassLeavesChecksToTheirLane(t *testing.T) {
	port := newSchedulePort()
	port.row.job.Check = &core.JobCheck{}
	if tickSchedulePass(t, tickScheduleWindow(t, 60_000, false), port, 60_000); len(port.calls) != 0 {
		t.Fatalf("a check was sent as a message: %v", port.calls)
	}
}
