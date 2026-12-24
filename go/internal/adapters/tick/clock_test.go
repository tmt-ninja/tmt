package tick

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// The heartbeat reads the clock while a minute's work waits on it.
type scriptedClock struct {
	mu        sync.Mutex
	at        clockReading
	steps     []clockReading
	waitLimit int
	waits     int
}

func (c *scriptedClock) now() clockReading {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *scriptedClock) wait(ctx context.Context, until time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.waits++
	if c.waitLimit > 0 && c.waits > c.waitLimit {
		return errors.New("scripted clock exhausted")
	}
	if len(c.steps) == 0 {
		delta := until - c.at.elapsed
		if delta <= 0 {
			return errors.New("clock waited without advancing")
		}
		c.at = clockReading{wallMs: c.at.wallMs + uint64(delta/time.Millisecond), elapsed: until}
		return nil
	}
	c.at, c.steps = c.steps[0], c.steps[1:]
	return nil
}

type recordedClockLease struct{ renewed []uint64 }

func (*recordedClockLease) Verify() error { return nil }

func (l *recordedClockLease) Renew(at uint64) error {
	l.renewed = append(l.renewed, at)
	return nil
}

type clockProcessFunc func(context.Context, ports.ProcessSpec) (ports.Bounded, error)

func (f clockProcessFunc) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	return f(ctx, spec)
}

func TestFinishClockMatchesNativeCleanupOrder(t *testing.T) {
	workFailure := errors.New("clock work failed")
	closeFailure := errors.New("storage close failed")
	for _, test := range []struct {
		name                 string
		opened               bool
		work, close, release error
		want                 error
		code                 string
		status               int
	}{
		{name: "success", opened: true},
		{name: "work failure", opened: true, work: workFailure, want: workFailure, code: "TICK_IO", status: 1},
		{name: "close beats work", opened: true, work: ErrLeaseLost, close: closeFailure, want: closeFailure, code: "TICK_STORAGE_UNAVAILABLE", status: 1},
		{name: "release beats close and work", opened: true, work: errClockChildCleanup, close: closeFailure, release: ErrLeaseLost, want: ErrLeaseLost, code: "TICK_LEASE_LOST", status: 5},
		{name: "failed open keeps its error", work: errClockStorage, release: ErrLeaseLost, want: errClockStorage, code: "TICK_STORAGE_UNAVAILABLE", status: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls []string
			var closeStore func() error
			wantCalls := []string{"release"}
			if test.opened {
				closeStore = func() error {
					calls = append(calls, "close")
					return test.close
				}
				wantCalls = []string{"close", "release"}
			}
			err := finishClock(test.work, closeStore, func() error {
				calls = append(calls, "release")
				return test.release
			})
			if !errors.Is(err, test.want) || !slices.Equal(calls, wantCalls) {
				t.Fatalf("cleanup = %v, calls %v, want %v and %v", err, calls, test.want, wantCalls)
			}
			if err != nil {
				if code, _, status := Failure(err); code != test.code || status != test.status {
					t.Fatalf("cleanup mapped to %s exit %d, want %s exit %d", code, status, test.code, test.status)
				}
			}
		})
	}
}

// The check ends only after Digest, timers and jobs of the same minute are done,
// so this minute cannot finish if any of them waits for it.
func TestARunningCheckDelaysNothingElse(t *testing.T) {
	var others sync.WaitGroup
	others.Add(3)
	var jobs sync.Once
	run := clockWork{
		time: &scriptedClock{at: clockReading{wallMs: 59_000}}, lease: &recordedClockLease{}, leaseToken: "lease", executable: "/fixture/tmt",
		extensions: installedExtensions(t, "tmt-digest"), extensionEnv: []string{"TMT_EXECUTABLE=/fixture/tmt"}, cleanupUnconfirmed: func(error) bool { return false },
		runner: clockProcessFunc(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
			others.Done()
			return ports.Bounded{}, nil
		}),
		timerPass: func(context.Context, uint64, func() bool) error { others.Done(); return nil },
		jobPass: func(context.Context, *Window, ports.Process, uint64, func() bool) (JobPassReport, error) {
			jobs.Do(others.Done)
			return JobPassReport{Accepted: 1, Complete: true}, nil
		},
		checkPass: func(ctx context.Context, _ uint64, _ func() time.Duration) (CheckPassReport, error) {
			done := make(chan struct{})
			go func() { others.Wait(); close(done) }()
			select {
			case <-done:
				return CheckPassReport{OK: 1, Complete: true}, nil
			case <-time.After(10 * time.Second):
				return CheckPassReport{}, errors.New("other work waited for the check")
			}
		},
	}
	ok, err := run.run(t.Context(), false, func(report MinuteReport) error {
		if report.Checks.OK != 1 || report.Digest.State != "completed" || report.Jobs.Accepted == 0 {
			t.Errorf("report = %+v", report)
		}
		return nil
	})
	if err != nil || !ok {
		t.Fatalf("clock = %v, %v", ok, err)
	}
}

func TestFiniteClockAdmitsOneMinuteAndJoinsBothComponents(t *testing.T) {
	clock := &scriptedClock{at: clockReading{wallMs: 59_000}}
	lease := &recordedClockLease{}
	calls := make(chan ports.ProcessSpec, 2)
	timers := make(chan uint64, 1)
	run := clockWork{
		time: clock, lease: lease, leaseToken: "lease", executable: "/fixture/tmt", env: []string{"TMT_HOME=/private/tmt"},
		extensions: installedExtensions(t, "tmt-digest"), extensionEnv: []string{"TMT_EXECUTABLE=/fixture/tmt"}, workspaceCapture: true, cleanupUnconfirmed: func(error) bool { return false },
		timerPass: func(_ context.Context, now uint64, _ func() bool) error {
			timers <- now
			return nil
		},
		runner: clockProcessFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
			calls <- spec
			return ports.Bounded{Stdout: []byte(`{"sent":1}`)}, nil
		}),
		jobPass: func(_ context.Context, w *Window, _ ports.Process, now uint64, within func() bool) (JobPassReport, error) {
			if now != 59_000 || w.previous != -1_000 || !within() {
				t.Fatalf("finite observation at %d after %d", now, w.previous)
			}
			return JobPassReport{Accepted: 1, Complete: true}, nil
		},
	}
	count := 0
	ok, err := run.run(t.Context(), false, func(report MinuteReport) error {
		count++
		if len(timers) != 1 || <-timers != 59000 {
			t.Fatal("timer pass not joined for the admitted minute")
		}
		if !report.Complete || report.Stopped || report.StartedAtMs != 59_000 || report.EndedAtMs != 60_000 ||
			report.Digest.State != "completed" || string(report.Digest.Result) != `{"sent":1}` ||
			report.WorkspaceCapture.State != "completed" ||
			report.Jobs.Accepted != 1 || len(calls) != 2 {
			t.Fatalf("minute report %+v, %d joined calls", report, len(calls))
		}
		return nil
	})
	if err != nil || !ok || count != 1 || !slices.Equal(lease.renewed, []uint64{59_000}) {
		t.Fatalf("clock result %v, %v, %d reports, renewals %v", ok, err, count, lease.renewed)
	}
	for range 2 {
		spec := <-calls
		path, env := run.executable, run.env
		if spec.Args[0] == "tick" {
			path, env = filepath.Join(run.extensions, "tmt-digest"), run.extensionEnv
		}
		if spec.Path != path || !slices.Equal(spec.Env, env) || spec.MaxOut != 1024*1024 || spec.MaxStderr != 8192 {
			t.Fatalf("component outside clock scope: %+v", spec)
		}
		switch spec.Args[0] {
		case "api":
			if spec.Timeout != 5*time.Second || string(spec.Stdin) != `{"version":1,"operation":"workspace.capture","input":{}}` {
				t.Fatalf("capture invocation %+v", spec)
			}
		case "tick":
			if spec.Timeout != 16*time.Second || !slices.Equal(spec.Args,
				[]string{"tick", "--component-lease", "lease", "--component-until-ms", "60000"}) {
				t.Fatalf("Digest invocation %+v", spec)
			}
		default:
			t.Fatalf("unexpected component %+v", spec)
		}
	}
}

func TestForegroundClockSkipsRollbackAndNeverReconstructsAbsence(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	clock := &scriptedClock{at: clockReading{wallMs: 119_000}, waitLimit: 3, steps: []clockReading{
		{wallMs: 55_000, elapsed: time.Second},
		{wallMs: 56_000, elapsed: 11 * time.Second},
		{wallMs: 180_000, elapsed: 12 * time.Second},
	}}
	lease := &recordedClockLease{}
	captures := 0
	run := clockWork{
		time: clock, lease: lease, workspaceCapture: true, cleanupUnconfirmed: func(error) bool { return false },
		runner: clockProcessFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
			if !slices.Equal(spec.Args, []string{"api"}) {
				t.Fatalf("unexpected command %v", spec.Args)
			}
			captures++
			return ports.Bounded{}, nil
		}),
		jobPass: func(_ context.Context, w *Window, _ ports.Process, now uint64, _ func() bool) (JobPassReport, error) {
			if now != 119_000 && now != 180_000 || w.previous != 119_000 {
				t.Fatalf("foreground observation at %d after %d", now, w.previous)
			}
			if now == 180_000 {
				cancel()
			}
			err := w.Observe(now)
			return JobPassReport{Complete: true}, err
		},
	}
	var starts []uint64
	var stopped bool
	ok, err := run.run(ctx, true, func(report MinuteReport) error {
		starts = append(starts, report.StartedAtMs)
		stopped = report.Stopped
		return nil
	})
	if err != nil || !ok || !stopped || captures != 2 || !slices.Equal(starts, []uint64{119_000, 180_000}) ||
		!slices.Equal(lease.renewed, []uint64{119_000, 56_000, 180_000}) {
		t.Fatalf("result %v, %v, stopped %v, captures %d, starts %v, renewals %v", ok, err, stopped, captures, starts, lease.renewed)
	}
}

func TestClockDoesNotStartAnotherChildAfterUnconfirmedCleanup(t *testing.T) {
	unconfirmed := errors.New("test child cleanup unconfirmed")
	started, joined := make(chan struct{}), make(chan struct{})
	run := clockWork{
		time: &scriptedClock{at: clockReading{wallMs: 59_000}}, lease: &recordedClockLease{}, extensions: installedExtensions(t, "tmt-digest"), extensionEnv: []string{"TMT_EXECUTABLE=/fixture/tmt"}, workspaceCapture: true,
		cleanupUnconfirmed: func(err error) bool { return errors.Is(err, unconfirmed) },
		runner: clockProcessFunc(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
			if spec.Args[0] == "tick" {
				close(started)
				<-ctx.Done()
				close(joined)
				return ports.Bounded{}, ctx.Err()
			}
			<-started
			return ports.Bounded{}, unconfirmed
		}),
		jobPass: func(context.Context, *Window, ports.Process, uint64, func() bool) (JobPassReport, error) {
			t.Fatal("scheduled pass ran after unconfirmed cleanup")
			return JobPassReport{}, nil
		},
	}
	ok, err := run.run(t.Context(), true, func(MinuteReport) error {
		t.Fatal("clock published another minute after unconfirmed child cleanup")
		return nil
	})
	if ok || !errors.Is(err, errClockChildCleanup) {
		t.Fatalf("clock completed despite unconfirmed cleanup: %v, %v", ok, err)
	}
	select {
	case <-joined:
	default:
		t.Fatal("clock returned before joined sibling")
	}
}

// clockJobFixture is a private store with one owner and one repeating job.
func clockJobFixture(t *testing.T, seconds int64, priority string) (home.Root, *storage.Storage, *core.OrchJob) {
	t.Helper()
	world := t.TempDir()
	t.Setenv("HOME", world)
	t.Setenv("PATH", world)
	t.Setenv("TMUX_PANE", "")
	root := storagetest.Seed(t, filepath.Join(world, "database"))
	ctx := t.Context()
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	owner := core.IdentityID("22222222-2222-4222-8222-222222222222")
	err = store.Write(ctx, func(tx ports.StoreTx) error {
		return tx.Identities().Insert(core.Identity{ID: owner, Name: "Owner", CanonicalName: "owner", Lifetime: core.LifetimeSaved}, 59_000)
	})
	if err != nil {
		t.Fatal(err)
	}
	fence, err := store.ReadJobWriteFence(ctx, core.OrchJobWriteQuery{})
	if err != nil {
		t.Fatal(err)
	}
	added, err := store.ApplyJobWrite(ctx, core.OrchJobWrite{Actor: &core.JobActor{RecordedUser: true}, Expected: fence, Definition: &core.OrchJobDefinition{
		OwnerID: &owner, Message: "clock causal message",
		Schedule: core.OrchJobSchedule{Kind: core.OrchJobEvery, Zone: "UTC", Seconds: seconds}, Priority: priority,
	}})
	if err != nil || added.Job == nil {
		t.Fatalf("job fixture %+v, %v", added, err)
	}
	return root, store, added.Job
}

// Matches the native orchestration/tick.rs causal live-slot and stopped-clock
// assertions with real private storage and an injected wall clock and runner.
func TestClockAdmitsScheduledSlotAndReleasesOnCancellation(t *testing.T) {
	root, store, job := clockJobFixture(t, 1, "normal")
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	clock := &scriptedClock{at: clockReading{wallMs: 59_000}, waitLimit: 1}
	calls := 0
	runner := clockProcessFunc(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		calls++
		var request struct {
			Operation  string
			Originator string
			Input      json.RawMessage
		}
		if err := json.Unmarshal(spec.Stdin, &request); err != nil || request.Operation != "orchestration.job.run" || request.Originator != "anonymous" {
			t.Fatalf("unexpected child input %s, %v", spec.Stdin, err)
		}
		input, valid := orchestration.DecodeJobRun(request.Input)
		if !valid || input.SlotMs != 60_000 || input.JobID != job.ID {
			t.Fatalf("scheduled command %+v, valid %v", input, valid)
		}
		status, err := Status(root, clock.now().wallMs)
		if err != nil || status.State != "running" || status.Holder == nil || status.Holder.PID != uint32(os.Getpid()) {
			t.Fatalf("child ran without the owned clock: %+v, %v", status, err)
		}
		service := storage.NewRequestService(store, fixedClockMs(clock.now().wallMs))
		view, failure := orchestration.RunJob(ctx, service, input, core.Originator{Kind: core.OriginatorUnknown}, nil, 1, nil)
		if failure != nil || view.Created == nil || !*view.Created {
			t.Fatalf("job admission %+v, %v", view, failure)
		}
		body, err := json.Marshal(view)
		stop()
		return ports.Bounded{Stdout: body}, err
	})
	var reports []MinuteReport
	ok, err := runClock(ctx, root, RunOptions{Executable: "/fixture/tmt", Build: "test", Foreground: true},
		clock, runner, func(error) bool { return false }, func(report MinuteReport) error {
			reports = append(reports, report)
			return nil
		})
	if err != nil || !ok || calls != 1 || len(reports) != 2 || !reports[1].Stopped ||
		reports[1].Jobs.Accepted != 1 || reports[1].Digest.State != "not_installed" ||
		reports[1].WorkspaceCapture.State != "not_started" {
		t.Fatalf("clock result %v, %v, %d calls, reports %+v", ok, err, calls, reports)
	}
	stopped, err := Status(root, clock.now().wallMs)
	if err != nil || stopped.State != "stopped" || stopped.Holder != nil {
		t.Fatalf("closed clock %+v, %v", stopped, err)
	}
	page, err := store.ReadJobs(t.Context(), core.OrchJobQuery{JobID: &job.ID, Limit: 1, NowMs: clock.now().wallMs})
	runs := page.RecentRuns[job.ID]
	if err != nil || len(runs) != 1 || runs[0].SlotMs != 60_000 ||
		runs[0].Receipt.OperationID != core.OrchJobOperationID(*job, 60_000) ||
		len(runs[0].Receipt.Items) != 1 || runs[0].Receipt.Items[0].Acceptance != core.DispatchQueued {
		t.Fatalf("durable scheduled run %+v, %v", runs, err)
	}
}

// The #8712 case: an unreadable Digest file refuses a due low message. The next
// slot runs after the file is repaired.
func TestClockKeepsAFailedStartUntilTheJobRuns(t *testing.T) {
	root, store, job := clockJobFixture(t, 60, "low")
	config := filepath.Join(root.Dir, "digest.toml")
	if err := os.WriteFile(config, []byte("enabled = invalid-value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pass := func(wallMs uint64) JobPassReport {
		t.Helper()
		clock := &scriptedClock{at: clockReading{wallMs: wallMs}}
		runner := clockProcessFunc(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
			var request struct{ Input json.RawMessage }
			if err := json.Unmarshal(spec.Stdin, &request); err != nil {
				t.Fatal(err)
			}
			input, _ := orchestration.DecodeJobRun(request.Input)
			view, failure := orchestration.RunJob(ctx, storage.NewRequestService(store, fixedClockMs(clock.now().wallMs)), input,
				core.Originator{Kind: core.OriginatorUnknown}, nil, 1, nil)
			if failure != nil {
				return ports.Bounded{ExitCode: 1, Stdout: []byte(`{"error":{"code":"` + failure.Code + `","message":"` + failure.Message + `"}}`)}, nil
			}
			body, err := json.Marshal(view)
			return ports.Bounded{Stdout: body}, err
		})
		var jobs JobPassReport
		if _, err := runClock(t.Context(), root, RunOptions{Executable: "/fixture/tmt", Build: "test"}, clock, runner,
			func(error) bool { return false }, func(report MinuteReport) error { jobs = report.Jobs; return nil }); err != nil {
			t.Fatal(err)
		}
		return jobs
	}
	read := func(now uint64) orchestration.JobRow {
		t.Helper()
		view, failure := orchestration.ReadJobs(t.Context(), store, core.OrchJobQuery{JobID: &job.ID, Limit: 1, NowMs: now})
		if failure != nil {
			t.Fatal(failure)
		}
		return view.Jobs[0]
	}
	report := pass(68_000)
	if report.Complete || report.Accepted != 0 || len(report.Failures) != 1 || report.Failures[0].Code != "CONFIG_ERROR" ||
		report.Failures[0].SlotMs != 60_000 || !report.Failures[0].Recorded {
		t.Fatalf("failed pass %+v", report)
	}
	row := read(68_000)
	if row.LastRun != nil || len(row.RecentRuns) != 0 || row.LastFailure == nil || row.LastFailure.SlotMs != 60_000 ||
		row.LastFailure.RecordedAtMs != 68_000 || row.LastFailure.Code != "CONFIG_ERROR" || !row.LastFailure.Current ||
		!strings.Contains(row.LastFailure.Message, "digest.toml") {
		t.Fatalf("job after the failure %+v, %+v", row, row.LastFailure)
	}
	// The clock does not retry the slot: the job tries again at its next one.
	if row.State != "on" || row.NextRunAtMs == nil || *row.NextRunAtMs != 120_000 {
		t.Fatalf("a failed job does not say when it runs next: %+v", row)
	}
	if err := os.WriteFile(config, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if report := pass(128_000); report.Accepted != 1 || len(report.Failures) != 0 {
		t.Fatalf("repaired pass %+v", report)
	}
	row = read(128_000)
	if row.LastRun == nil || row.LastRun.SlotMs != 120_000 || len(row.RecentRuns) != 1 ||
		row.LastFailure == nil || row.LastFailure.SlotMs != 60_000 || row.LastFailure.Current {
		t.Fatalf("job after the run %+v, %+v", row, row.LastFailure)
	}
}

type fixedClockMs uint64

func (c fixedClockMs) NowMs() int64 { return int64(c) }
