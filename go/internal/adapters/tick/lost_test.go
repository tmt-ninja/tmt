package tick

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// manyJobs is a port with several jobs and room for a number of calls.
type manyJobs struct {
	jobs  []tickJob
	room  int
	calls []string
}

func (p *manyJobs) ready() bool                                            { return p.room > 0 }
func (p *manyJobs) page(_, _ uint64) ([]tickJob, *uint64, error)           { return p.jobs, nil, nil }
func (p *manyJobs) wakeAdmissionMs() (uint64, error)                       { return 0, nil }
func (p *manyJobs) recordFailure(core.OrchJob, int64, string, string) bool { return true }
func (p *manyJobs) run(job core.OrchJob, slot int64) (orchestration.JobRunView, error) {
	p.room--
	p.calls = append(p.calls, fmt.Sprintf("%s@%d", job.ID, slot/60_000))
	return orchestration.JobRunView{Outcome: core.OrchJobRunAccepted, Created: new(true)}, nil
}

func manyJobsAt(count int, seconds int64) *manyJobs {
	p := &manyJobs{}
	for i := range count {
		p.jobs = append(p.jobs, tickJob{job: core.OrchJob{ID: fmt.Sprintf("j%d", i), OwnerAvailable: true,
			Schedule: core.OrchJobSchedule{Kind: core.OrchJobEvery, Zone: "UTC", Seconds: seconds}}})
	}
	return p
}

func TestJobsThatAMinuteDidNotReachRunInTheNextPass(t *testing.T) {
	const hour = 60
	for _, later := range []uint64{1, 20} { // minutes; the second is past the observation window
		p := manyJobsAt(5, 3600)
		w := tickScheduleWindow(t, 9*hour*60_000-500, true)
		pass := func(at uint64, room int) JobPassReport {
			t.Helper()
			p.room = room
			w.BeginMinute(at)
			report, err := w.runJobs(at, p)
			if err != nil {
				t.Fatal(err)
			}
			return report
		}
		if report := pass(9*hour*60_000+500, 3); report.Complete || !slices.Equal(p.calls, []string{"j0@540", "j1@540", "j2@540"}) {
			t.Fatalf("first minute ran %v, %+v", p.calls, report)
		}
		p.calls = nil
		if report := pass((9*hour+later)*60_000, 10); !report.Complete || !slices.Equal(p.calls, []string{"j3@540", "j4@540"}) {
			t.Fatalf("%d minutes later ran %v, %+v", later, p.calls, report)
		}
		p.calls = nil
		pass((9*hour+later)*60_000+1000, 10)
		if len(p.calls) != 0 {
			t.Fatalf("ran again: %v", p.calls)
		}
	}
}

func TestJobsThatAreAlwaysDueTakeTurns(t *testing.T) {
	p := manyJobsAt(4, 60)
	w := tickScheduleWindow(t, 60_000, true)
	for minute := uint64(2); minute < 6; minute++ {
		p.room = 3
		w.BeginMinute(minute * 60_000)
		if _, err := w.runJobs(minute*60_000, p); err != nil {
			t.Fatal(err)
		}
	}
	for _, job := range p.jobs {
		if ran := slices.IndexFunc(p.calls, func(call string) bool { return strings.HasPrefix(call, job.job.ID+"@") }); ran < 0 {
			t.Errorf("%s never ran: %v", job.job.ID, p.calls)
		}
	}
}

func TestAComputerThatSleptRunsEachJobOnce(t *testing.T) {
	p := newSchedulePort()
	p.row.job.Schedule.Seconds = 3600
	const hour = uint64(3_600_000)
	w := tickScheduleWindow(t, 7*hour+1000, true)
	tickSchedulePass(t, w, p, 7*hour+2000)
	for _, at := range []uint64{12*hour + 900_000, 12*hour + 901_000} {
		tickSchedulePass(t, w, p, at)
	}
	if !slices.Equal(p.calls, []int64{12 * int64(hour)}) {
		t.Fatalf("after the sleep ran %v", p.calls)
	}
	// A job that was made while the clock could not look has no earlier time.
	p.calls, p.row.job.ChangedMs = nil, new(int64(20*hour+1))
	tickSchedulePass(t, w, p, 20*hour+600_000)
	if len(p.calls) != 0 {
		t.Fatalf("ran for a time before the change: %v", p.calls)
	}
}

func TestAComputerThatSleptRunsAMissedCheckOnce(t *testing.T) {
	const hour = uint64(3_600_000)
	lane, pass := newCheckPass(checkJob("a", 3600))
	lane.last["a"] = 7 * int64(hour)
	for _, at := range []uint64{7*hour + 60_000, 12*hour + 900_000, 12*hour + 960_000} {
		runCheckPass(t, pass, at, time.Minute)
	}
	if len(lane.runs) != 1 || lane.runs[0].SlotMs != 12*int64(hour) || len(lane.missed) != 0 {
		t.Fatalf("runs = %+v, missed %v", lane.runs, lane.missed)
	}
}

func TestAStartRightAfterAStopLeavesAClock(t *testing.T) {
	for name, pause := range map[string]time.Duration{"at once": 0, "after the clock decided": 1500 * time.Millisecond} {
		t.Run(name, func(t *testing.T) {
			root := backgroundRoot(t)
			program := fixtureProgram(t)
			ctx, cancel := context.WithCancel(t.Context())
			clocks := make(chan error, 4)
			starter := Starter{Executable: program, Spawn: func(string, []string, []string) error {
				go func() { clocks <- RunBackground(ctx, root, RunOptions{Executable: program, Build: "test"}) }()
				return nil
			}}
			now := func() uint64 { return uint64(time.Now().UnixMilli()) }
			start := func() string {
				t.Helper()
				if err := starter.Request(t.Context(), root, now()); err != nil {
					t.Fatal(err)
				}
				status, err := Status(root, now())
				if err != nil || status.State != "running" {
					t.Fatalf("after a start: %+v, %v", status, err)
				}
				return status.Holder.Token
			}
			start()
			if err := StopService(root, now()); err != nil {
				t.Fatal(err)
			}
			time.Sleep(pause)
			second := start()
			// A clock that decided to end is gone after its next look.
			time.Sleep(2500 * time.Millisecond)
			if status, err := Status(root, now()); err != nil || status.State != "running" || status.Holder.Token != second {
				t.Fatalf("the clock that the start relied on is gone: %+v, %v", status, err)
			}
			cancel()
			for range 1 + len(clocks) {
				if err := <-clocks; err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestAStartAfterADeclinedClockNeedNotWait(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	automaticStart(t, root, needed, 1_000_000, true)
	if err := StopService(root, 1_000_001); err != nil {
		t.Fatal(err)
	}
	if err := declineStart(root); err != nil {
		t.Fatal(err)
	}
	if begun, _, err := BeginRequestedStart(root, ServiceAuto, 1_000_002); err != nil || !begun {
		t.Fatalf("start = %t, %v", begun, err)
	}
}

func TestAClockThatLostAChildDoesNotReturnEveryMinute(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	const now = 10_000_000
	automaticStart(t, root, needed, now, true)
	if err := failService(root, *backgroundFault(errClockChildCleanup, now+1000)); err != nil {
		t.Fatal(err)
	}
	automaticStart(t, root, needed, now+2*serviceStartEvery, false)
	if MayStart(root, awakeAt(now+2*serviceStartEvery)) {
		t.Fatal("a caller was told to try")
	}
	automaticStart(t, root, needed, now+1000+serviceCleanupWait, true)
}

func TestAJobWhoseChildEndsSlowlyKeepsTheLease(t *testing.T) {
	clock := &sharedClock{at: clockReading{wallMs: 60_000}}
	lease := &beatLease{beats: make(chan uint64, 8)}
	work := clockWork{time: clock, lease: lease, extensions: t.TempDir(),
		cleanupUnconfirmed: func(error) bool { return false },
		runner:             clockProcessFunc(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) { return ports.Bounded{}, nil }),
		jobPass: func(ctx context.Context, _ *Window, _ ports.Process, _ uint64, _ func() bool) (JobPassReport, error) {
			<-lease.beats // the beat of the minute
			clock.advance(15_000, 15*time.Second)
			select {
			case at := <-lease.beats:
				if at != 75_000 {
					t.Errorf("beat at %d", at)
				}
			case <-time.After(10 * time.Second):
				t.Error("the lease was not renewed while the job's child ended")
			}
			clock.advance(60_000, time.Minute)
			return JobPassReport{Complete: true}, nil
		}}
	if _, err := work.run(t.Context(), false, func(MinuteReport) error { return nil }); err != nil {
		t.Fatal(err)
	}
}

func damageLease(t *testing.T, root home.Root) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root.Dir, dirName, recordName), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestADamagedLeaseIsReplacedByTheLockHolder(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	const now = 1_000_000
	lease := holdClock(t, root, "run", now)
	damageLease(t, root)
	if status := checkStatus(t, root, now+1, "unconfirmed"); !status.Damaged || status.Holder != nil {
		t.Fatalf("status = %+v", status)
	}
	if status := serviceState(t, root, needed, now+1, "unconfirmed"); status.LastError == nil || status.LastError.Code != "SERVICE_LEASE_DAMAGED" {
		t.Fatalf("service = %+v", status)
	}
	var busy *BusyError
	if _, err := Acquire(root, "run", "test", nil, now+1); !errors.As(err, &busy) {
		t.Fatalf("a second clock got %v", err)
	}
	if err := lease.Renew(now + 2); err != nil {
		t.Fatal(err)
	}
	if status := checkStatus(t, root, now+3, "running"); status.Damaged || status.Holder.Token != lease.holder.Token {
		t.Fatalf("repaired status = %+v", status)
	}
	crash(t, lease)
	damageLease(t, root)
	if status := checkStatus(t, root, now+4, "stale"); !status.Damaged {
		t.Fatalf("status = %+v", status)
	}
	next := holdClock(t, root, "run", now+5)
	if status := checkStatus(t, root, now+6, "running"); status.Holder.Token != next.holder.Token {
		t.Fatalf("the next clock = %+v", status)
	}
}

func TestAStartWaitsForAClockThatGivesUpItsLock(t *testing.T) {
	root := backgroundRoot(t)
	lease := holdClock(t, root, "run", uint64(time.Now().UnixMilli()))
	if err := lease.dir.Remove(recordName); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(200*time.Millisecond, func() { _ = lease.lock.Close() })
	started := 0
	starter := Starter{Executable: fixtureProgram(t), Spawn: func(string, []string, []string) error {
		started++
		_, err := ChangeService(root, func(r *ServiceRecord) bool { r.Background = lease.holder.Token; return true })
		return err
	}}
	if err := starter.Request(t.Context(), root, uint64(time.Now().UnixMilli())); err != nil || started != 1 {
		t.Fatalf("started %d clocks, %v", started, err)
	}
}

// The moment between the clock's decision and the release of its lock is short,
// so this holds it open.
func TestAStartSeesWhetherTheStoppedClockDecidedToEnd(t *testing.T) {
	for name, decided := range map[string]bool{"before the decision": false, "after it": true} {
		t.Run(name, func(t *testing.T) {
			root := backgroundRoot(t)
			now := func() uint64 { return uint64(time.Now().UnixMilli()) }
			lease := holdClock(t, root, "run", now())
			token := lease.holder.Token
			if adopted, err := adoptService(root, token); err != nil || !adopted {
				t.Fatal(adopted, err)
			}
			watch := &backgroundWatch{root: root, token: token, executable: fixtureProgram(t)}
			if err := StopService(root, now()); err != nil {
				t.Fatal(err)
			}
			watch.end.Store(true)
			if decided {
				if !watch.decide() {
					t.Fatal("the clock did not obey the stop")
				}
				time.AfterFunc(200*time.Millisecond, func() { _ = lease.Close() })
			}
			started := 0
			starter := Starter{Executable: fixtureProgram(t), Spawn: func(string, []string, []string) error {
				started++
				_, err := ChangeService(root, func(r *ServiceRecord) bool { r.Background = token; return true })
				return err
			}}
			if err := starter.Request(t.Context(), root, now()); err != nil {
				t.Fatal(err)
			}
			if decided != (started == 1) {
				t.Fatalf("started %d clocks", started)
			}
			if !decided && (watch.decide() || watch.end.Load()) {
				t.Fatal("the clock ends although the stop was taken back")
			}
		})
	}
}

// A reading of the clock is old as soon as it is there. This holds open the
// moment in which the clock that it shows goes away.
func TestARequestedStartGoesOnWhenTheClockItSawIsGone(t *testing.T) {
	const now = 1_000_000
	for name, test := range map[string]struct {
		state string
		// prepare leaves the clock as the start sees it, and returns its end.
		prepare func(t *testing.T, root home.Root, lease *Lease) (end func() error)
	}{
		"a stopped clock": {"running", func(t *testing.T, root home.Root, lease *Lease) func() error {
			if adopted, err := adoptService(root, lease.holder.Token); err != nil || !adopted {
				t.Fatal(adopted, err)
			}
			if err := EndBackgroundClock(root); err != nil {
				t.Fatal(err)
			}
			return lease.Close
		}},
		"a clock without its record": {"unconfirmed", func(t *testing.T, _ home.Root, lease *Lease) func() error {
			if err := lease.dir.Remove(recordName); err != nil {
				t.Fatal(err)
			}
			return lease.lock.Close
		}},
	} {
		t.Run(name, func(t *testing.T) {
			root := home.Root{Dir: t.TempDir()}
			end := test.prepare(t, root, holdClock(t, root, "run", now))
			seen := checkStatus(t, root, now, test.state)
			if err := end(); err != nil {
				t.Fatal(err)
			}
			if begun, wait, err := claimRequestedStart(root, seen, now); err != nil || begun || !wait {
				t.Fatalf("start after the old reading = %t, wait %t, %v; want to ask again", begun, wait, err)
			}
			if begun, _, err := BeginRequestedStart(root, ServiceAuto, now); err != nil || !begun {
				t.Fatalf("next start = %t, %v", begun, err)
			}
		})
	}
}
