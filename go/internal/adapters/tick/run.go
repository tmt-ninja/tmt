package tick

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/extcmd"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type RunOptions struct {
	Executable string
	// Extensions is the folder where this installation has its extensions.
	Extensions string
	Build      string
	Foreground bool
	// Background is a clock that TMT started by itself: it proves what it needs,
	// obeys the service record and ends without work. It implies Foreground.
	Background       bool
	WorkspaceCapture bool
	SendTimer        TimerSend
	Checks           func(*storage.Storage) CheckLane
	// Started runs once beside the first minute of every clock.
	Started func(context.Context, *storage.Storage)
}

// ChildReapWait is how long the clock waits for the end of a child that it
// killed. On a loaded computer the kernel can need many seconds, and the clock
// keeps its lease meanwhile.
const ChildReapWait = 20 * time.Second

var errClockStorage = errors.New("Clock storage is unavailable.")

// RunBackground is the whole life of a clock that TMT started by itself. It
// records its own failure, because nobody reads its output.
func RunBackground(ctx context.Context, root home.Root, options RunOptions) error {
	options.Foreground, options.Background = true, true
	err := endHungClock(ctx, root)
	if err == nil {
		_, err = Run(ctx, root, options, func(MinuteReport) error { return nil })
	}
	return settleBackground(ctx, root, err)
}

// settleBackground records how a background clock ended.
func settleBackground(ctx context.Context, root home.Root, err error) error {
	// A record must not bring back a home that was removed.
	_, gone := os.Stat(filepath.Join(root.Dir, dirName))
	if ctx.Err() != nil && onlyEnded(err, ctx.Err()) || errors.Is(err, errClockDeclined) {
		// Told to end before it worked: that is no failure.
		if gone != nil {
			return nil
		}
		return declineStart(root)
	}
	fault := backgroundFault(err, uint64(time.Now().UnixMilli()))
	if fault == nil {
		return nil
	}
	if gone != nil {
		return err
	}
	return errors.Join(err, failService(root, *fault))
}

// onlyEnded reports that err says nothing but reason, the end of the context.
// A failure that travels with it, such as a child that did not end, still counts.
func onlyEnded(err, reason error) bool {
	if err == reason {
		return true
	}
	switch wrapped := err.(type) {
	case interface{ Unwrap() error }:
		return onlyEnded(wrapped.Unwrap(), reason)
	case interface{ Unwrap() []error }:
		found := false
		for _, part := range wrapped.Unwrap() {
			if part == errClockStorage {
				continue // where the clock was, not why it ended
			}
			if !onlyEnded(part, reason) {
				return false
			}
			found = true
		}
		return found
	}
	return false
}

// Run owns one clock lifetime. Component children finish before storage and
// the clock lease are closed. Only the foreground caller supplies cancellation.
func Run(ctx context.Context, root home.Root, options RunOptions, emit func(MinuteReport) error) (bool, error) {
	return runClock(ctx, root, options, systemClock{start: time.Now()}, process.Runner{ReapWait: ChildReapWait},
		func(err error) bool { return errors.Is(err, process.ErrChildCleanupUnconfirmed) }, emit)
}

func runClock(ctx context.Context, root home.Root, options RunOptions, clock clockTime, runner ports.Process,
	cleanupUnconfirmed func(error) bool, emit func(MinuteReport) error) (complete bool, err error) {
	if !filepath.IsAbs(options.Executable) {
		return false, ErrInvalid
	}
	mode := "once"
	if options.Foreground {
		mode = "run"
	}
	pane := leasePane(os.Getenv("TMUX_PANE"))
	lease, err := Acquire(root, mode, options.Build, pane, clock.now().wallMs)
	if err != nil {
		return false, err
	}
	var closeStore func() error
	defer func() { err = finishClock(err, closeStore, lease.Close) }()

	store, err := storage.Open(ctx, root)
	if err != nil {
		return false, errors.Join(errClockStorage, err)
	}
	closeStore = store.Close
	var ending, decide, unneeded func() bool
	if options.Background {
		watched, watch, err := beginBackground(ctx, root, store, lease.holder.Token, options.Executable)
		if err != nil {
			return false, err
		}
		defer watch.stop()
		ctx, ending, decide, unneeded = watched, watch.end.Load, watch.decide, watch.unneeded
	}
	token := lease.holder.Token
	missedFrom := beginClock(root, ownClockProcess(ctx, token), clock.now().wallMs)
	defer func() { endClock(root, token, clock.now().wallMs, lease.holder.HeartbeatAtMs, unneeded) }()
	if options.Started != nil {
		var started sync.WaitGroup
		started.Go(func() { options.Started(ctx, store) })
		defer started.Wait()
	}
	env := childEnv(root)
	extensionEnv, err := extcmd.Environment(root)
	if err != nil {
		return false, err
	}
	jobs := ScheduledJobs{
		Storage: store, Lease: lease, SchemaVersion: uint64(storage.SchemaVersion),
		Executable: options.Executable, Env: env,
		Now: func() uint64 { return clock.now().wallMs },
	}
	work := clockWork{
		time: clock, lease: lease, leaseToken: lease.holder.Token, executable: options.Executable,
		env: env, runner: runner, extensions: options.Extensions, extensionEnv: extensionEnv, workspaceCapture: options.WorkspaceCapture,
		cleanupUnconfirmed: cleanupUnconfirmed, ending: ending, decide: decide, missedFrom: missedFrom,
		idleScan: func() bool {
			record, err := ReadService(root)
			return err == nil && slices.Contains(record.Duties, DutyIdleScan)
		},
		timerPass: func(ctx context.Context, now uint64, within func() bool) error {
			return runTimers(ctx, root, store, now, within, lease.Verify, options.SendTimer)
		},
		jobPass: func(ctx context.Context, window *Window, runner ports.Process, now uint64, within func() bool) (JobPassReport, error) {
			bound := jobs
			bound.Runner = runner
			return window.runScheduledJobs(ctx, bound, now, within)
		},
	}
	if options.Checks != nil {
		port := func(ctx context.Context) clockJobPort {
			return clockJobPort{ScheduledJobs: jobs, ctx: ctx}
		}
		checks := checkPass{
			lane:   options.Checks(store),
			missed: missedRange{from: int64(missedFrom), through: int64(clock.now().wallMs)},
			verify: func(ctx context.Context) error { return port(ctx).current() },
			page: func(ctx context.Context, after, now uint64) ([]tickJob, *uint64, error) {
				return port(ctx).page(after, now)
			},
		}
		work.checkPass = checks.run
	}
	return work.run(ctx, options.Foreground, emit)
}

// Native tick/clock.rs closes storage before releasing the lease and
// gives release errors precedence. A failed open retains its own error,
// matching native Lease::Drop.
// leaseDiagnostics is the process's stderr.
var leaseDiagnostics io.Writer = os.Stderr

func finishClock(workErr error, closeStore, releaseLease func() error) error {
	if closeStore == nil {
		// Native drops the unreleased lease here; a release that fails is
		// told on stderr with its code (tick/lease.rs :191-198).
		if err := releaseLease(); err != nil {
			code, _, _ := Failure(err)
			_, _ = fmt.Fprintf(leaseDiagnostics, "Tick lease cleanup unconfirmed: %s\n", code)
		}
		return workErr
	}
	closeErr := closeStore()
	if err := releaseLease(); err != nil {
		return err
	}
	if closeErr != nil {
		return errors.Join(errClockStorage, closeErr)
	}
	return workErr
}

// Failure maps the clock's stable native errors for its CLI entry points.
func Failure(err error) (code, message string, status int) {
	var busy *BusyError
	switch {
	case errors.Is(err, errClockChildCleanup):
		return componentUnconfirmed, errClockChildCleanup.Error(), 1
	case errors.As(err, &busy):
		return "TICK_CLOCK_RUNNING", busy.Error(), 5
	case errors.Is(err, ErrLeaseLost):
		return "TICK_LEASE_LOST", ErrLeaseLost.Error(), 5
	case errors.Is(err, errSchemaChanged):
		return "TICK_SCHEMA_CHANGED", errSchemaChanged.Error(), 5
	case errors.Is(err, ErrInvalid):
		return "TICK_INPUT_INVALID", ErrInvalid.Error(), 1
	case errors.Is(err, errClockStorage):
		if problem, ok := storage.UpdateProblem(err); ok {
			return "TICK_STORAGE_UNAVAILABLE", problem, 1
		}
		return "TICK_STORAGE_UNAVAILABLE", errClockStorage.Error(), 1
	default:
		return "TICK_IO", fmt.Sprintf("Tick I/O failed: %v", err), 1
	}
}

// leasePane is native tick/lease.rs :137-139: the pane is recorded only when
// TMUX_PANE is UTF-8, not empty, at most 128 bytes and without a control
// character; any other value acquires the lease without a pane.
func leasePane(value string) *string {
	if value == "" || !safeText(value, 128) {
		return nil
	}
	return &value
}

// childEnv is the environment of tick's own children, the core's api call
// for a scheduled job and the Digest command.
func childEnv(root home.Root) []string { return home.ChildEnv(os.Environ(), root) }
