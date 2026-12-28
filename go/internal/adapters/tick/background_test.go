package tick

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func within(t *testing.T, limit time.Duration, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(limit); !done(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no %s within %s", what, limit)
		}
	}
}

func startWatch(t *testing.T, grace, idle time.Duration, needed bool) (home.Root, *backgroundWatch, context.Context) {
	t.Helper()
	root := home.Root{Dir: t.TempDir()}
	token := leaseToken()
	if adopted, err := adoptService(root, token); err != nil || !adopted {
		t.Fatal(adopted, err)
	}
	watch := &backgroundWatch{root: root, token: token, executable: fixtureProgram(t), grace: grace, idle: idle,
		needed: func(context.Context) (bool, error) { return needed, nil }}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); watch.run(ctx, cancel, time.Millisecond) }()
	t.Cleanup(func() { cancel(); <-done })
	return root, watch, ctx
}

// fixtureProgram is a file in the place of an installed tmt.
// installedExtensions is an installation's folder with these extensions.
func installedExtensions(t *testing.T, names ...string) string {
	t.Helper()
	folder := t.TempDir()
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(folder, name), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	return folder
}

func TestClockSkipsADutyWhoseProgramIsNotInstalled(t *testing.T) {
	// PATH has both programs, and the installation has neither.
	t.Setenv("PATH", installedExtensions(t, "tmt-digest", "tmt-ops"))
	at := func(n uint64) clockReading {
		return clockReading{wallMs: n * 60_000, elapsed: time.Duration(n) * time.Minute}
	}
	clock := &scriptedClock{at: at(100)}
	var done atomic.Bool
	work := clockWork{
		time: clock, lease: &recordedClockLease{}, extensions: t.TempDir(), ending: done.Load,
		idleScan: func() bool { return true }, cleanupUnconfirmed: func(error) bool { return false },
		runner: clockProcessFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
			t.Errorf("ran %+v", spec)
			return ports.Bounded{}, nil
		}),
		jobPass: func(context.Context, *Window, ports.Process, uint64, func() bool) (JobPassReport, error) {
			if clock.now().wallMs/60_000 == 101 {
				done.Store(true)
			} else {
				clock.steps = append(clock.steps, at(101))
			}
			return JobPassReport{Complete: true}, nil
		},
	}
	var reports []MinuteReport
	if _, err := work.run(t.Context(), true, func(report MinuteReport) error { reports = append(reports, report); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(reports) != 2 || reports[1].IdleScan == nil {
		t.Fatalf("reports = %+v", reports)
	}
	for name, report := range map[string]componentReport{"tmt-digest": reports[0].Digest, "tmt-ops": *reports[1].IdleScan} {
		if report.State != "not_installed" || report.Text() != "skipped: "+name+" is not installed in "+work.extensions {
			t.Errorf("%s = %+v", name, report)
		}
	}
	if !reports[1].Complete {
		t.Error("a skipped duty failed the minute")
	}
}

func fixtureProgram(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tmt")
	if err := os.WriteFile(path, nil, 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestBackgroundClockEndsWithItsInstallation(t *testing.T) {
	_, watch, ctx := startWatch(t, 0, time.Hour, true)
	if err := os.Remove(watch.executable); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the clock outlived its program")
	}
}

func TestBackgroundClockObeysAStopAndAStartTakesItBack(t *testing.T) {
	root, watch, ctx := startWatch(t, time.Hour, time.Hour, true)
	if err := StopService(root, 1000); err != nil {
		t.Fatal(err)
	}
	within(t, 5*time.Second, "end after a stop", watch.end.Load)
	if ctx.Err() != nil {
		t.Fatal("work in progress was cancelled before the grace ended")
	}
	if _, err := ReplaceService(root, func(r *ServiceRecord) bool { r.StoppedAtMs = nil; return true }); err != nil {
		t.Fatal(err)
	}
	within(t, 5*time.Second, "return to work", func() bool { return !watch.end.Load() })
}

func TestBackgroundClockCancelsWorkAfterTheGrace(t *testing.T) {
	root, _, ctx := startWatch(t, 20*time.Millisecond, time.Hour, true)
	if err := EndBackgroundClock(root); err != nil {
		t.Fatal(err)
	}
	within(t, 5*time.Second, "cancel", func() bool { return ctx.Err() != nil })
}

func TestBackgroundClockEndsWithoutWorkOrRecord(t *testing.T) {
	_, watch, _ := startWatch(t, time.Hour, 20*time.Millisecond, false)
	within(t, 5*time.Second, "end without work", watch.end.Load)
	for name, change := range map[string]func(root home.Root) error{
		"removed home": func(root home.Root) error { return os.RemoveAll(root.Dir) },
		"damaged record": func(root home.Root) error {
			return os.WriteFile(filepath.Join(root.Dir, dirName, serviceName), []byte("{"), 0600)
		},
		"another clock": func(root home.Root) error { _, err := adoptService(root, leaseToken()); return err },
	} {
		root, watch, _ := startWatch(t, time.Hour, time.Hour, true)
		if err := change(root); err != nil {
			t.Fatal(name, err)
		}
		within(t, 5*time.Second, name, watch.end.Load)
	}
}

func TestAnEndingClockStartsNoMoreWork(t *testing.T) {
	var ending atomic.Bool
	clock := &scriptedClock{at: clockReading{wallMs: 60_000}, waitLimit: 3}
	passes := 0
	work := clockWork{
		time: clock, lease: &recordedClockLease{}, ending: ending.Load,
		runner: clockProcessFunc(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
			t.Error("a child started")
			return ports.Bounded{}, nil
		}),
		checkPass: func(_ context.Context, _ uint64, remaining func() time.Duration) (CheckPassReport, error) {
			return CheckPassReport{Complete: true}, nil
		},
		jobPass: func(context.Context, *Window, ports.Process, uint64, func() bool) (JobPassReport, error) {
			passes++
			ending.Store(true)
			return JobPassReport{Complete: true}, nil
		},
	}
	if ok, err := work.run(t.Context(), true, func(MinuteReport) error { return nil }); err != nil || !ok || passes != 1 {
		t.Fatalf("run = %t, %v after %d passes", ok, err, passes)
	}
}

func TestIdleScanSkipsTheFirstMinuteAndALongGap(t *testing.T) {
	const minute = uint64(60_000)
	at := func(n uint64) clockReading {
		return clockReading{wallMs: n * minute, elapsed: time.Duration(n) * time.Minute}
	}
	var scans []uint64
	clock := &scriptedClock{at: at(100)}
	// Each minute's work moves the clock to the next reading.
	next := []clockReading{at(101), at(106), at(112), at(113)}
	var done atomic.Bool
	work := clockWork{
		time: clock, lease: &recordedClockLease{}, executable: "/fixture/tmt", extensions: installedExtensions(t, "tmt-ops"), ending: done.Load,
		idleScan:           func() bool { scans = append(scans, clock.now().wallMs/minute); return true },
		cleanupUnconfirmed: func(error) bool { return false },
		runner: clockProcessFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
			if !slices.Equal(spec.Args, []string{"squad", "cron", "idle-scan", "--json"}) || filepath.Base(spec.Path) != "tmt-ops" || spec.Timeout >= 20*time.Second {
				t.Errorf("unexpected child %+v", spec)
			}
			return ports.Bounded{Stdout: []byte("{}")}, nil
		}),
		jobPass: func(context.Context, *Window, ports.Process, uint64, func() bool) (JobPassReport, error) {
			if len(next) == 0 {
				done.Store(true)
				return JobPassReport{Complete: true}, nil
			}
			// The wait after this pass ends the minute at the next reading.
			clock.steps, next = next[:1:1], next[1:]
			return JobPassReport{Complete: true}, nil
		},
	}
	var reports []MinuteReport
	if _, err := work.run(t.Context(), true, func(report MinuteReport) error { reports = append(reports, report); return nil }); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(scans, []uint64{101, 106, 113}) || len(reports) != 5 {
		t.Fatalf("scans at %v in %d minutes", scans, len(reports))
	}
	for i, report := range reports {
		if scanned := report.IdleScan != nil; scanned != (i == 1 || i == 2 || i == 4) || scanned && report.IdleScan.State != "completed" {
			t.Fatalf("minute %d reports %+v", i, report.IdleScan)
		}
	}
}

func backgroundRoot(t *testing.T) home.Root {
	t.Helper()
	world := t.TempDir()
	t.Setenv("HOME", world)
	t.Setenv("PATH", world)
	t.Setenv("TMUX_PANE", "")
	return storagetest.Seed(t, filepath.Join(world, "home"))
}

func TestBackgroundClockRunsUntilAPersonStopsIt(t *testing.T) {
	root := backgroundRoot(t)
	result := make(chan error, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	go func() { result <- RunBackground(ctx, root, RunOptions{Executable: fixtureProgram(t), Build: "test"}) }()
	now := func() uint64 { return uint64(time.Now().UnixMilli()) }
	within(t, 10*time.Second, "background clock", func() bool {
		status, err := ObserveService(root, needed, now())
		return err == nil && status.State == "running" && status.Holder.Kind == "background"
	})
	// A second clock finds the first one and leaves no error.
	if err := RunBackground(ctx, root, RunOptions{Executable: fixtureProgram(t), Build: "test"}); err != nil {
		t.Fatal(err)
	}
	if err := StopService(root, now()); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the clock ignored the stop")
	}
	if status := serviceState(t, root, needed, now(), "stopped_by_user"); status.LastError != nil || status.Holder != nil {
		t.Fatalf("after a stop: %+v", status)
	}
	// A clock that a stop overtook gives the lease back.
	if err := RunBackground(ctx, root, RunOptions{Executable: fixtureProgram(t), Build: "test"}); err != nil {
		t.Fatal(err)
	}
	serviceState(t, root, needed, now(), "stopped_by_user")
}

func TestBackgroundClockWithoutItsHostGivesTheLeaseBack(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	root := backgroundRoot(t)
	// A short path: a unix socket's name has a small limit.
	dir, err := os.MkdirTemp("", "clk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0700); _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "host.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	id := core.IdentityID("22222222-2222-4222-8222-222222222222")
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		if err := tx.Identities().Insert(core.Identity{ID: id, Name: "Member", CanonicalName: "member", Lifetime: core.LifetimeSaved}, 1); err != nil {
			return err
		}
		reservation := core.BindingReservation{
			Target: core.Binding{ID: "33333333-3333-4333-8333-333333333333", IdentityID: id, PaneID: "%1", PanePID: 10,
				Server: core.ServerEvidence{Host: "tmux", ID: "44444444-4444-4444-8444-444444444444", Socket: socket, PID: 10, StartTime: "1"}},
			Publisher: core.ProcessIncarnation{PID: 10, StartIdentity: "1"}, CreatedAtMs: 1, ExpiresAtMs: 60_000}
		if ok, err := tx.Bindings().Reserve(reservation, nil); err != nil || !ok {
			return errors.Join(err, errors.New("no reservation"))
		}
		binding, err := tx.Bindings().Activate(reservation, nil, 2)
		if err == nil && binding == nil {
			err = errors.New("no binding")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// Only PATH names tmux; what is recorded of the server does not.
	if err := probeClock(t.Context(), store); !errors.Is(err, errClockTmux) {
		t.Fatalf("a host without its program = %v", err)
	}
	if err := os.WriteFile(filepath.Join(os.Getenv("PATH"), "tmux"), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := probeClock(t.Context(), store); err != nil {
		t.Fatalf("a reachable host was refused: %v", err)
	}
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := RunBackground(ctx, root, RunOptions{Executable: fixtureProgram(t), Build: "test"}); !errors.Is(err, errClockHost) {
		t.Fatalf("run without its host = %v", err)
	}
	status := serviceState(t, root, needed, uint64(time.Now().UnixMilli()), "failed")
	if status.LastError.Code != "TICK_HOST_UNREACHABLE" {
		t.Fatalf("last error = %+v", status.LastError)
	}
	if err := errors.Join(os.Chmod(dir, 0700), listener.Close()); err != nil {
		t.Fatal(err)
	}
	if err := probeClock(t.Context(), store); err != nil {
		t.Fatalf("a host that is gone stopped the clock: %v", err)
	}
}

func TestBackgroundClockThatCannotWriteTheStoreGivesTheLeaseBack(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	root := backgroundRoot(t)
	// The clock can take its lease, but the store cannot keep its journal.
	if err := errors.Join(os.Mkdir(filepath.Join(root.Dir, dirName), 0700), os.Chmod(root.Dir, 0500)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(root.Dir, 0700) })
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := RunBackground(ctx, root, RunOptions{Executable: fixtureProgram(t), Build: "test"}); err == nil {
		t.Fatal("a clock ran without a writable store")
	}
	if status := serviceState(t, root, needed, uint64(time.Now().UnixMilli()), "failed"); status.LastError.Code != "TICK_STORAGE_UNAVAILABLE" {
		t.Fatalf("last error = %+v", status.LastError)
	}
}

func TestUpgradeHonorsStopWhileTheOldClockDrains(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	lease, err := Acquire(root, "run", "old", nil, Now().WallMs)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	starter := Starter{Executable: fixtureProgram(t), Spawn: func(string, []string, []string) error { t.Error("started a replacement"); return nil }}
	// A foreground clock stays even when its build differs.
	if err := starter.ReplaceOlder(root, "new"); err != nil {
		t.Fatal(err)
	}
	if adopted, err := adoptService(root, lease.holder.Token); err != nil || !adopted {
		t.Fatal(adopted, err)
	}
	if err := starter.ReplaceOlder(root, "old"); err != nil {
		t.Fatal(err)
	}
	if record, err := ReadService(root); err != nil || record.EndToken != "" {
		t.Fatalf("same build was stopped: %+v, %v", record, err)
	}
	done := make(chan error, 1)
	go func() { done <- starter.ReplaceOlder(root, "new") }()
	within(t, 5*time.Second, "drain request", func() bool {
		r, err := ReadService(root)
		return err == nil && r.EndToken == lease.holder.Token
	})
	if err := StopService(root, Now().WallMs); err != nil {
		t.Fatal(err)
	}
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if r, err := ReadService(root); err != nil || r.StoppedAtMs == nil {
		t.Fatalf("lost stop: %+v, %v", r, err)
	}
}

// A clock can be told to end while it still waits to prove that it can write.
func TestAClockToldToEndInItsSelfTestLeavesNoError(t *testing.T) {
	root := backgroundRoot(t)
	db, err := sql.Open("sqlite", "file:"+root.Database+"?mode=rw")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	writer, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if _, err := writer.ExecContext(t.Context(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	now := func() uint64 { return uint64(time.Now().UnixMilli()) }
	if begun, _, err := BeginRequestedStart(root, ServiceAuto, now()); err != nil || !begun {
		t.Fatal(begun, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- RunBackground(ctx, root, RunOptions{Executable: fixtureProgram(t), Build: "test"}) }()
	within(t, 10*time.Second, "the lease", func() bool {
		status, err := Status(root, now())
		return err == nil && status.State == "running"
	})
	cancel()
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	record, err := ReadService(root)
	if err != nil || record.LastError != nil || record.AttemptAtMs != nil || record.Background != "" {
		t.Fatalf("record = %+v, %v", record, err)
	}
}

func TestAFailureThatTravelsWithTheEndIsStillRecorded(t *testing.T) {
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	unended := errors.Join(context.Canceled, process.ErrChildCleanupUnconfirmed)
	for name, row := range map[string]struct {
		ctx   context.Context
		err   error
		quiet bool
	}{
		"the end alone":               {ended, context.Canceled, true},
		"the end in the store":        {ended, errors.Join(errClockStorage, fmt.Errorf("open: %w", context.Canceled)), true},
		"a child that did not end":    {ended, unended, false},
		"the same in the store":       {ended, errors.Join(errClockStorage, fmt.Errorf("open: %w", unended)), false},
		"the clock's own word":        {ended, errClockChildCleanup, false},
		"the store failed":            {ended, errClockStorage, false},
		"nobody told it to end":       {t.Context(), context.Canceled, false},
		"its self-test took too long": {ended, errors.Join(errClockStorage, context.DeadlineExceeded), false},
	} {
		t.Run(name, func(t *testing.T) {
			root := returnRoot(t)
			if begun, _, err := BeginRequestedStart(root, ServiceAuto, 1_000_000); err != nil || !begun {
				t.Fatal(begun, err)
			}
			err := settleBackground(row.ctx, root, row.err)
			record, readErr := ReadService(root)
			if readErr != nil || (err == nil) != row.quiet || (record.LastError == nil) != row.quiet || (record.AttemptAtMs == nil) != row.quiet {
				t.Fatalf("settled as %v; record %+v, %v", err, record, readErr)
			}
		})
	}
}
