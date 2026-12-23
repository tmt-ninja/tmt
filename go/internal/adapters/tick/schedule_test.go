package tick

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

type schedulePort struct {
	row       tickJob
	calls     []int64
	stopAfter int
	wakeAfter uint64
	failure   error
	result    orchestration.JobRunView
	recorded  []string
}

func newSchedulePort() *schedulePort {
	created := true
	return &schedulePort{
		row: tickJob{job: core.OrchJob{
			ID: "11111111-1111-4111-8111-111111111111", OwnerAvailable: true,
			Schedule: core.OrchJobSchedule{Kind: core.OrchJobEvery, Zone: "UTC", Seconds: 10},
		}},
		result: orchestration.JobRunView{Outcome: core.OrchJobRunAccepted, Created: &created},
	}
}

func (p *schedulePort) ready() bool {
	return p.stopAfter == 0 || len(p.calls) < p.stopAfter
}

func (p *schedulePort) page(_, _ uint64) ([]tickJob, *uint64, error) {
	return []tickJob{p.row}, nil, nil
}

func (p *schedulePort) wakeAdmissionMs() (uint64, error) { return p.wakeAfter, nil }

func (p *schedulePort) run(_ core.OrchJob, slot int64) (orchestration.JobRunView, error) {
	p.calls = append(p.calls, slot)
	return p.result, p.failure
}

func (p *schedulePort) recordFailure(_ core.OrchJob, slot int64, code, message string) bool {
	p.recorded = append(p.recorded, fmt.Sprintf("%d %s %s", slot, code, message))
	return true
}

func tickScheduleWindow(t *testing.T, start uint64, foreground bool) *Window {
	t.Helper()
	window, err := NewWindow(start, foreground)
	if err != nil {
		t.Fatal(err)
	}
	return window
}

func tickSchedulePass(t *testing.T, window *Window, port *schedulePort, now uint64) JobPassReport {
	t.Helper()
	report, err := window.runJobs(now, port)
	if err != nil {
		t.Fatal(err)
	}
	return report
}

// These cases map to the native adapters/src/tick/schedule/tests.rs.
func TestTickScheduleSubminuteRollbackAndFiniteWindow(t *testing.T) {
	p := newSchedulePort()
	w := tickScheduleWindow(t, 100_000, true)
	if report := tickSchedulePass(t, w, p, 135_000); report.Accepted != 3 ||
		!slices.Equal(p.calls, []int64{110_000, 120_000, 130_000}) {
		t.Fatalf("active slots %v report %+v", p.calls, report)
	}
	p.calls = nil
	tickSchedulePass(t, w, p, 125_000)
	if len(p.calls) != 0 {
		t.Fatalf("rollback ran %v", p.calls)
	}
	w = tickScheduleWindow(t, 135_000, false)
	tickSchedulePass(t, w, p, 135_000)
	if !slices.Equal(p.calls, []int64{80_000, 90_000, 100_000, 110_000, 120_000, 130_000}) {
		t.Fatalf("finite slots %v", p.calls)
	}
}

func TestTickScheduleGapCapAndFreshLifetimes(t *testing.T) {
	p := newSchedulePort()
	tickSchedulePass(t, tickScheduleWindow(t, 1, true), p, 1_000_000)
	var expected []int64
	for n := int64(71); n <= 100; n++ {
		expected = append(expected, n*10_000)
	}
	if !slices.Equal(p.calls, expected) {
		t.Fatalf("gap slots %v", p.calls)
	}
	for _, start := range []uint64{10_000, 60_000, 300_000, 10_000_000} {
		p = newSchedulePort()
		w := tickScheduleWindow(t, start, true)
		tickSchedulePass(t, w, p, start)
		if len(p.calls) != 0 {
			t.Fatalf("new lifetime at %d ran %v", start, p.calls)
		}
		tickSchedulePass(t, w, p, start+10_000)
		if !slices.Equal(p.calls, []int64{int64(start) + 10_000}) {
			t.Fatalf("first active slots at %d: %v", start, p.calls)
		}
	}
}

func TestTickScheduleDeadlineAndUncertaintyStopNewCalls(t *testing.T) {
	p := newSchedulePort()
	p.stopAfter = 1
	w := tickScheduleWindow(t, 100_000, true)
	if report := tickSchedulePass(t, w, p, 135_000); report.Complete ||
		!slices.Equal(p.calls, []int64{110_000}) {
		t.Fatalf("deadline slots %v report %+v", p.calls, report)
	}
	p = newSchedulePort()
	p.failure = ErrLeaseLost
	w = tickScheduleWindow(t, 100_000, true)
	report := tickSchedulePass(t, w, p, 135_000)
	if report.Complete || len(report.Failures) != 1 ||
		report.Failures[0] != (jobFailure{
			JobID: p.row.job.ID, SlotMs: 110_000, OperationID: core.OrchJobOperationID(p.row.job, 110_000), Code: "TICK_LEASE_LOST",
		}) {
		t.Fatalf("uncertain result %+v", report)
	}
	tickSchedulePass(t, w, p, 145_000)
	if !slices.Equal(p.calls, []int64{110_000}) {
		t.Fatalf("uncertain job retried %v", p.calls)
	}
}

func TestTickSchedulePendingHoldAndWakeSpacing(t *testing.T) {
	p := newSchedulePort()
	p.row.job.Pending = &core.OrchJobPending{Revision: 1, SlotMs: 90_000}
	p.row.routineHold = true
	w := tickScheduleWindow(t, 100_000, true)
	tickSchedulePass(t, w, p, 135_000)
	if len(p.calls) != 0 {
		t.Fatalf("held job ran %v", p.calls)
	}
	p.row.routineHold = false
	p.wakeAfter = 150_000
	tickSchedulePass(t, w, p, 145_000)
	if len(p.calls) != 0 {
		t.Fatalf("job ran before admission %v", p.calls)
	}
	tickSchedulePass(t, w, p, 155_000)
	if !slices.Equal(p.calls, []int64{90_000}) {
		t.Fatalf("pending slot %v", p.calls)
	}
}

func TestTickScheduleAcceptanceRequiresCreatedEvidence(t *testing.T) {
	p := newSchedulePort()
	w := tickScheduleWindow(t, 100_000, true)
	p.result.Created = nil
	report := tickSchedulePass(t, w, p, 115_000)
	if report.Complete || report.Accepted != 0 || len(report.Failures) != 1 ||
		report.Failures[0].Code != "TICK_PROTOCOL_INVALID" {
		t.Fatalf("malformed acceptance %+v", report)
	}
	replay := false
	p.result.Created = &replay
	if !w.BeginMinute(125_000) {
		t.Fatal("new minute refused")
	}
	report = tickSchedulePass(t, w, p, 125_000)
	if !report.Complete || report.Recovered != 1 || report.Accepted != 0 {
		t.Fatalf("replay %+v", report)
	}
}

func TestTickScheduleMinuteGateKeepsUncertaintyAcrossRollback(t *testing.T) {
	w := tickScheduleWindow(t, 59_999, true)
	w.failed = make(map[string]struct{})
	var admitted []uint64
	for _, now := range []uint64{60_000, 60_001, 119_999, 59_999, 1, 119_999} {
		if w.BeginMinute(now) {
			admitted = append(admitted, now)
		}
		w.failed["uncertain job"] = struct{}{}
	}
	if !slices.Equal(admitted, []uint64{60_000}) || len(w.failed) != 1 {
		t.Fatalf("admitted %v, uncertain jobs %v", admitted, w.failed)
	}
	if !w.BeginMinute(180_000) || len(w.failed) != 0 || w.BeginMinute(120_000) || w.BeginMinute(180_000) {
		t.Fatalf("minute jump left uncertainty: %v", w.failed)
	}
}

func TestTickScheduleRecordsOnlyWhatItMay(t *testing.T) {
	for _, tc := range []struct {
		failure error
		want    []string
	}{
		{&core.RequestFailure{Code: "CONFIG_ERROR", Message: "Fix it."}, []string{"60000 CONFIG_ERROR Fix it."}},
		{&core.RequestFailure{Code: "not a code", Message: "unsafe"}, []string{"60000 TICK_PROTOCOL_INVALID " + errJobProtocol.Error()}},
		{errors.New("open /private/path"), []string{"60000 TICK_CALL_UNCONFIRMED " + errJobUnconfirmed.Error()}},
		{errJobUnconfirmed, []string{"60000 TICK_CALL_UNCONFIRMED " + errJobUnconfirmed.Error()}},
		{errStopped, nil},
		{ErrLeaseLost, nil},
		{errSchemaChanged, nil},
	} {
		port := newSchedulePort()
		port.row.job.Schedule.Seconds, port.failure = 60, tc.failure
		report := tickSchedulePass(t, tickScheduleWindow(t, 61_000, false), port, 61_000)
		if !slices.Equal(port.recorded, tc.want) || len(report.Failures) != 1 || report.Failures[0].Recorded != (tc.want != nil) {
			t.Errorf("%v: recorded %q, report %+v", tc.failure, port.recorded, report)
		}
	}
}
