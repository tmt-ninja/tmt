//go:build darwin || linux

package tick

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/config"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func returnRoot(t *testing.T) home.Root {
	dir := t.TempDir()
	return home.Root{Dir: dir, Config: filepath.Join(dir, "config.json")}
}

// crash leaves a lease behind as a killed clock does: its record stays, and
// its lock is free.
func crash(t *testing.T, lease *Lease) {
	t.Helper()
	if err := lease.lock.Close(); err != nil {
		t.Fatal(err)
	}
	lease.lock = nil
}

func manualMode(t *testing.T, root home.Root) {
	t.Helper()
	if err := os.WriteFile(root.Config, []byte(`{"service":{"mode":"manual"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if mode, err := config.ServiceMode(root); err != nil || mode != ServiceManual {
		t.Fatalf("mode = %q, %v", mode, err)
	}
}

func TestACrashedClockReturnsAndSaysWhenItEnded(t *testing.T) {
	root := returnRoot(t)
	const now = 10_000_000
	if mayReturn(root, awakeAt(now)) {
		t.Fatal("a clock that never ran returns")
	}
	lease := holdClock(t, root, "run", now)
	beginClock(root, &ClockProcess{Token: lease.holder.Token, PID: 1}, now)
	if err := lease.Renew(now + 10_000); err != nil {
		t.Fatal(err)
	}
	if status := serviceState(t, root, needed, now+11_000, "running"); status.EndedAtMs != nil || mayReturn(root, awakeAt(now+11_000)) {
		t.Fatalf("a running clock = %+v", status)
	}
	crash(t, lease)
	if status := serviceState(t, root, needed, now+12_000, "stopped"); status.EndedAtMs == nil || *status.EndedAtMs != now+10_000 || !mayReturn(root, awakeAt(now+12_000)) {
		t.Fatalf("after a crash = %+v", status)
	}

	// The next clock fails before it works: the time and the missed jobs stay.
	failed := holdClock(t, root, "run", now+70_000)
	if err := failed.Close(); err != nil {
		t.Fatal(err)
	}
	if status := serviceState(t, root, needed, now+71_000, "stopped"); *status.EndedAtMs != now+10_000 {
		t.Fatalf("a failed start moved the end: %+v", status)
	}
	next := holdClock(t, root, "run", now+130_000)
	if from := beginClock(root, &ClockProcess{Token: next.holder.Token, PID: 1}, now+130_000); from != now+10_000-uint64(minuteMillis) {
		t.Fatalf("missed from %d", from)
	}
	endClock(root, next.holder.Token, now+140_000, now+130_000, nil)
	if err := next.Close(); err != nil {
		t.Fatal(err)
	}
	if status := serviceState(t, root, needed, now+141_000, "stopped"); *status.EndedAtMs != now+140_000 || !mayReturn(root, awakeAt(now+141_000)) {
		t.Fatalf("after an orderly end = %+v", status)
	}

	// Nothing is scheduled any more, so nobody asks again.
	automaticStart(t, root, ServiceNeed{Mode: ServiceAuto}, now+142_000, false)
	if mayReturn(root, awakeAt(now+142_000)) {
		t.Fatal("a clock without work returns")
	}
}

func TestAPersonsStopIsNoGap(t *testing.T) {
	root := returnRoot(t)
	const now = 10_000_000
	lease := holdClock(t, root, "run", now)
	beginClock(root, &ClockProcess{Token: lease.holder.Token, PID: 1}, now)
	if err := StopService(root, now+1000); err != nil {
		t.Fatal(err)
	}
	endClock(root, lease.holder.Token, now+2000, now, nil)
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	if mayReturn(root, awakeAt(now+100_000)) {
		t.Fatal("a stopped clock returns")
	}
	record, err := ReadService(root)
	if err != nil || record.missedFrom(now+100_000) != 0 {
		t.Fatalf("jobs are missed during a stop: %+v, %v", record, err)
	}
	if begun, _, err := BeginRequestedStart(root, ServiceAuto, now+3_600_000); err != nil || !begun {
		t.Fatal(begun, err)
	}
	if from := beginClock(root, &ClockProcess{Token: leaseToken(), PID: 1}, now+3_600_100); from != now+3_600_000 {
		t.Fatalf("missed from %d", from)
	}
}

func TestInManualModeOnlyAPersonsClockReturns(t *testing.T) {
	root := returnRoot(t)
	manualMode(t, root)
	manual := ServiceNeed{Mode: ServiceManual, Scheduled: true}
	const now = 10_000_000
	lease := holdClock(t, root, "run", now)
	beginClock(root, &ClockProcess{Token: lease.holder.Token, PID: 1}, now)
	crash(t, lease)
	automaticStart(t, root, manual, now+1000, false)
	if mayReturn(root, awakeAt(now+1000)) {
		t.Fatal("a clock that no person started returns")
	}
	if begun, _, err := BeginRequestedStart(root, ServiceManual, now+2000); err != nil || !begun {
		t.Fatal(begun, err)
	}
	if !mayReturn(root, awakeAt(now+70_000)) {
		t.Fatal("a person's clock does not return")
	}
	automaticStart(t, root, manual, now+70_000, true)
	if err := StopService(root, now+71_000); err != nil {
		t.Fatal(err)
	}
	automaticStart(t, root, manual, now+200_000, false)
}

func TestAHungClockNeedsASecondLook(t *testing.T) {
	root := returnRoot(t)
	const now = 10_000_000
	lease := holdClock(t, root, "run", now)
	beginClock(root, &ClockProcess{Token: lease.holder.Token, PID: 1}, now)
	const expired = now + leaseMillis
	if mayReturn(root, awakeAt(expired-1)) {
		t.Fatal("replaced before the lease ran out")
	}
	if status := serviceState(t, root, needed, expired, "unconfirmed"); !status.Holder.LeaseExpired || status.EndedAtMs != nil {
		t.Fatalf("a hang = %+v", status.Holder)
	}
	look := func(at uint64, may, start bool) {
		t.Helper()
		if got := mayReturn(root, awakeAt(at)); got != may {
			t.Fatalf("may return at %d = %t", at, got)
		}
		automaticStart(t, root, needed, at, start)
	}
	look(expired, true, false)
	look(expired+hangConfirm-1, false, false)
	// The computer slept, and the clock beats again: this is another sight.
	if err := lease.Renew(expired + hangConfirm); err != nil {
		t.Fatal(err)
	}
	look(expired+hangConfirm, false, false)
	again := uint64(expired + hangConfirm + leaseMillis)
	look(again, true, false)
	look(again+hangConfirm, true, true)
	serviceState(t, root, needed, again+hangConfirm+1, "starting")

	// A person's start does not wait for a second look.
	if begun, _, err := BeginRequestedStart(root, ServiceAuto, again+hangConfirm+serviceStartWait); err != nil || !begun {
		t.Fatal(begun, err)
	}
}

// A lid that opens for a moment leaves the first look behind, and the next
// wake finds the same heartbeat hours later.
func TestSleepIsNoSecondLookAtAHungClock(t *testing.T) {
	root := returnRoot(t)
	const now, hours, awake = 10_000_000, 5 * 3_600_000, 700_000
	lease := holdClock(t, root, "run", now)
	beginClock(root, &ClockProcess{Token: lease.holder.Token, PID: 1}, now)
	look := func(at Moment, want bool) {
		t.Helper()
		if may := mayReturn(root, at); may != want {
			t.Fatalf("may return at %+v = %t", at, may)
		}
		if begun, err := BeginAutomaticStart(root, needed, at); err != nil || begun != want {
			t.Fatalf("start at %+v = %t, %v", at, begun, err)
		}
	}
	automaticStart(t, root, needed, now+leaseMillis, false)
	first := Moment{WallMs: now + leaseMillis, AwakeMs: awake}
	if _, err := ChangeService(root, func(r *ServiceRecord) bool { r.Hang.SeenAwakeMs = first.AwakeMs; return true }); err != nil {
		t.Fatal(err)
	}
	look(Moment{WallMs: first.WallMs + hours, AwakeMs: awake + 1000}, false)
	look(Moment{WallMs: first.WallMs + hours + hangConfirm, AwakeMs: awake + hangConfirm - 1}, false)
	look(Moment{WallMs: first.WallMs + hours + hangConfirm, AwakeMs: awake + hangConfirm}, true)
}

// restingClock is a clock that ended because nothing was scheduled.
func restingClock(t *testing.T, now uint64) home.Root {
	t.Helper()
	root := returnRoot(t)
	lease := holdClock(t, root, "run", now)
	beginClock(root, &ClockProcess{Token: lease.holder.Token, PID: 1}, now)
	endClock(root, lease.holder.Token, now, now, func() bool { return true })
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	if mayReturn(root, awakeAt(now+1000)) {
		t.Fatal("a clock without work returns")
	}
	return root
}

func TestAfterARestAFailedStartIsTriedAgain(t *testing.T) {
	const now = 10_000_000
	root := restingClock(t, now)
	automaticStart(t, root, needed, now+1000, true)
	// The new clock fails before it works.
	if !mayReturn(root, awakeAt(now+1000+serviceStartEvery)) {
		t.Fatal("nobody asks for the clock again")
	}
	automaticStart(t, root, needed, now+1000+serviceStartEvery, true)
}

func TestWorkThatComesWhileAnIdleClockEndsBringsItBack(t *testing.T) {
	const now = 10_000_000
	t.Run("after its end", func(t *testing.T) {
		root := restingClock(t, now)
		if err := WantClock(root); err != nil || !mayReturn(root, awakeAt(now+1000)) {
			t.Fatalf("the clock stays away, %v", err)
		}
	})
	t.Run("during its last look", func(t *testing.T) {
		root := returnRoot(t)
		lease := holdClock(t, root, "run", now)
		beginClock(root, &ClockProcess{Token: lease.holder.Token, PID: 1}, now)
		wanted := make(chan error, 1)
		endClock(root, lease.holder.Token, now, now, func() bool {
			go func() { wanted <- WantClock(root) }()
			return true // it looked just before the job was written
		})
		if err := errors.Join(<-wanted, lease.Close()); err != nil || !mayReturn(root, awakeAt(now+1000)) {
			t.Fatalf("the clock stays away, %v", err)
		}
	})
	t.Run("before its last look", func(t *testing.T) {
		watch := backgroundWatch{}
		scheduled := false
		watch.needed = func(context.Context) (bool, error) { return scheduled, nil }
		if watch.unneeded() {
			t.Fatal("a clock that ends for another reason rests")
		}
		watch.idled.Store(true)
		if !watch.unneeded() {
			t.Fatal("an idle clock does not rest")
		}
		if scheduled = true; watch.unneeded() {
			t.Fatal("a clock with work rests")
		}
	})
}

// A hung clock can still end by itself when its replacement asks. The jobs of
// the time in which it stood still are missed all the same.
func TestAReplacedClockEndedWithItsLastHeartbeat(t *testing.T) {
	root := returnRoot(t)
	const now, stood = 10_000_000, 3_600_000
	lease := holdClock(t, root, "run", now)
	beginClock(root, &ClockProcess{Token: lease.holder.Token, PID: 1}, now)
	if begun, _, err := BeginRequestedStart(root, ServiceAuto, now+stood); err != nil || !begun {
		t.Fatal(begun, err)
	}
	endClock(root, lease.holder.Token, now+stood+100, lease.holder.HeartbeatAtMs, nil)
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	next := holdClock(t, root, "run", now+stood+200)
	if from := beginClock(root, &ClockProcess{Token: next.holder.Token, PID: 1}, now+stood+200); from != now-uint64(minuteMillis) {
		t.Fatalf("missed from %d", from)
	}
}

func processStart(t *testing.T, pid int) string {
	t.Helper()
	seen, err := (runtime.Observer{Process: process.Runner{}}).Observe(t.Context(), pid)
	if err != nil {
		t.Fatal(err)
	}
	return seen.Incarnation.Start
}

// hungClock is a clock that hangs: the lock is held here, and the process on
// its record is a real one.
func hungClock(t *testing.T) (home.Root, *Lease, *exec.Cmd) {
	t.Helper()
	root := returnRoot(t)
	then := uint64(time.Now().UnixMilli()) - 2*leaseMillis
	lease := holdClock(t, root, "run", then)
	program := exec.Command("/bin/sleep", "60")
	if err := program.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = program.Process.Kill(); _ = program.Wait() })
	lease.holder.PID = uint32(program.Process.Pid)
	if err := lease.dir.writeHolder(lease.holder); err != nil {
		t.Fatal(err)
	}
	beginClock(root, &ClockProcess{Token: lease.holder.Token, PID: lease.holder.PID, Start: processStart(t, program.Process.Pid)}, then)
	if begun, _, err := BeginRequestedStart(root, ServiceAuto, uint64(time.Now().UnixMilli())); err != nil || !begun {
		t.Fatal(begun, err)
	}
	return root, lease, program
}

func TestOnlyTheRecordedHungProcessIsEnded(t *testing.T) {
	t.Run("the clock itself", func(t *testing.T) {
		t.Parallel()
		root, lease, program := hungClock(t)
		ended := make(chan error, 1)
		go func() {
			_ = program.Wait()
			ended <- lease.lock.Close() // the kernel frees a dead process's lock
		}()
		if err := endHungClock(t.Context(), root); err != nil {
			t.Fatal(err)
		}
		if err := <-ended; err != nil || program.ProcessState.Success() {
			t.Fatalf("the process ended as %s, %v", program.ProcessState, err)
		}
		lease.lock = nil
	})
	for name, change := range map[string]func(*ServiceRecord){
		"another start":   func(r *ServiceRecord) { r.Clock.Start = "ps-v1:Sat Jan 1 00:00:00 2000" },
		"no start":        func(r *ServiceRecord) { r.Clock.Start = "" },
		"another process": func(r *ServiceRecord) { r.Clock.PID++ },
		"another clock":   func(r *ServiceRecord) { r.Clock.Token = leaseToken() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root, _, program := hungClock(t)
			if _, err := ChangeService(root, func(r *ServiceRecord) bool { change(r); return true }); err != nil {
				t.Fatal(err)
			}
			err := RunBackground(t.Context(), root, RunOptions{})
			if err == nil || !strings.Contains(err.Error(), "End that process yourself") {
				t.Fatalf("error = %v", err)
			}
			if seen := processStart(t, program.Process.Pid); seen == "" {
				t.Fatal("a process that is not the recorded clock was ended")
			}
			if record, err := ReadService(root); err != nil || record.LastError == nil || record.LastError.Code != "SERVICE_CLOCK_HUNG" {
				t.Fatalf("record = %+v, %v", record, err)
			}
		})
	}
	t.Run("beats again", func(t *testing.T) {
		t.Parallel()
		root, lease, program := hungClock(t)
		if err := lease.Renew(uint64(time.Now().UnixMilli())); err != nil {
			t.Fatal(err)
		}
		if err := RunBackground(t.Context(), root, RunOptions{}); err != nil {
			t.Fatal(err)
		}
		if processStart(t, program.Process.Pid) == "" {
			t.Fatal("a clock that beats again was ended")
		}
	})
}

func TestWatchAsksTheInstalledProgramOnlyWhenTheClockIsGone(t *testing.T) {
	root := returnRoot(t)
	now := uint64(time.Now().UnixMilli())
	lease := holdClock(t, root, "run", now)
	beginClock(root, &ClockProcess{Token: lease.holder.Token, PID: 1}, now)
	asked := make(chan ports.ProcessSpec, 1)
	runner := clockProcessFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		select {
		case asked <- spec:
		default:
		}
		return ports.Bounded{}, nil
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		Starter{Executable: "/prefix/bin/tmt", Environ: []string{"HOME=/home/person", "CLAUDECODE=1", "TMT_HOME=" + root.Dir}}.watch(ctx, root, runner, time.Millisecond, time.Millisecond)
	}()
	time.Sleep(50 * time.Millisecond)
	if len(asked) != 0 {
		t.Fatal("a running clock was asked for")
	}
	crash(t, lease)
	select {
	case spec := <-asked:
		if spec.Path != "/prefix/bin/tmt" || !slices.Equal(spec.Args, []string{"api"}) || !strings.Contains(string(spec.Stdin), `"service.ensure"`) ||
			slices.Contains(spec.Env, "CLAUDECODE=1") || !slices.Contains(spec.Env, "TMT_HOME="+root.Dir) {
			t.Fatalf("asked %+v", spec)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("nobody asked for the clock")
	}
	cancel()
	<-done
}

func TestMissedJobsRunOnceForTheirNewestTime(t *testing.T) {
	const hour = uint64(3_600_000)
	job := func(change func(*core.OrchJob)) *schedulePort {
		p := newSchedulePort()
		p.row.job.Schedule.Seconds = 60
		change(&p.row.job)
		return p
	}
	for _, tc := range []struct {
		name   string
		port   *schedulePort
		missed int64
		want   []int64
	}{
		{"many times", job(func(*core.OrchJob) {}), int64(10 * hour), []int64{int64(20 * hour)}},
		{"no gap", job(func(*core.OrchJob) {}), 0, nil},
		{"made later", job(func(j *core.OrchJob) { j.ChangedMs = new(int64(20 * hour)) }), int64(10 * hour), nil},
		{"changed in the gap", job(func(j *core.OrchJob) { j.ChangedMs = new(int64(15 * hour)) }), int64(10 * hour), []int64{int64(20 * hour)}},
		{"paused", job(func(j *core.OrchJob) { j.Pause = &core.OrchJobPause{By: "person"} }), int64(10 * hour), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := 20*hour + 500
			w := tickScheduleWindow(t, start, true)
			if tc.missed != 0 {
				w.previous = tc.missed
			}
			tickSchedulePass(t, w, tc.port, start)
			tickSchedulePass(t, w, tc.port, start+1000)
			if !slices.Equal(tc.port.calls, tc.want) {
				t.Fatalf("ran %v, want %v", tc.port.calls, tc.want)
			}
			// Then the job goes on as before.
			tc.port.calls = nil
			tickSchedulePass(t, w, tc.port, start+60_000)
			if tc.port.row.job.Pause == nil && !slices.Equal(tc.port.calls, []int64{int64(20*hour) + 60_000}) {
				t.Fatalf("next minute ran %v", tc.port.calls)
			}
		})
	}
}

func TestAMinuteThatEndsKeepsTheMissedJob(t *testing.T) {
	p := newSchedulePort()
	p.row.job.Schedule.Seconds = 3600
	const start = 20*3_600_000 + 30*60_000
	w := tickScheduleWindow(t, start, true)
	w.previous = 10 * 3_600_000
	stopped := &stoppedPort{schedulePort: p}
	if report, err := w.runJobs(start, stopped); err != nil || report.Complete || len(p.calls) != 0 {
		t.Fatalf("a pass without time = %+v, %v, %v", report, p.calls, err)
	}
	tickSchedulePass(t, w, p, start+60_000)
	if !slices.Equal(p.calls, []int64{20 * 3_600_000}) {
		t.Fatalf("ran %v", p.calls)
	}
}

type stoppedPort struct{ *schedulePort }

func (stoppedPort) ready() bool { return false }

func TestAMissedCheckRunsOnce(t *testing.T) {
	const hour = int64(3_600_000)
	lane, pass := newCheckPass(checkJob("a", 3600))
	lane.last["a"] = hour
	now := 5*hour + 30*checkMinute
	pass.missed = missedRange{from: hour + 60_000, through: now}
	if report := runCheckPass(t, pass, uint64(now), time.Second); report.Deferred != 1 || len(lane.missed) != 0 {
		t.Fatalf("without room = %+v, missed %v", report, lane.missed)
	}
	runCheckPass(t, pass, uint64(now+checkMinute), time.Minute)
	runCheckPass(t, pass, uint64(now+2*checkMinute), time.Minute)
	if len(lane.runs) != 1 || lane.runs[0].SlotMs != 5*hour || *lane.runs[0].MissedFromMs != 2*hour || len(lane.missed) != 0 {
		t.Fatalf("runs = %+v, missed %v", lane.runs, lane.missed)
	}
}
