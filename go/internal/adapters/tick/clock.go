package tick

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"errors"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/extcmd"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const (
	heartbeatInterval = 10 * time.Second
	idleScanGap       = uint64(5 * minuteMillis)
	idleScanLimit     = 15 * time.Second
)

type clockReading struct {
	wallMs  uint64
	elapsed time.Duration
}

// The elapsed clock does not follow wall-clock steps. Waiting never extends a
// minute when the wall clock goes backward.
type clockTime interface {
	now() clockReading
	wait(context.Context, time.Duration) error
}

type systemClock struct{ start time.Time }

func (c systemClock) now() clockReading {
	now := time.Now()
	return clockReading{wallMs: uint64(now.UnixMilli()), elapsed: now.Sub(c.start)}
}

func (c systemClock) wait(ctx context.Context, until time.Duration) error {
	timer := time.NewTimer(time.Until(c.start.Add(until)))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

type clockLease interface {
	Renew(uint64) error
	Verify() error
}

type clockWork struct {
	time       clockTime
	lease      clockLease
	leaseToken string
	executable string
	env        []string
	runner     ports.Process
	// extensions is the installation's folder of extension programs.
	extensions         string
	extensionEnv       []string
	workspaceCapture   bool
	cleanupUnconfirmed func(error) bool
	// ending is set for a background clock: no new work starts once it is true.
	ending func() bool
	// decide makes that end final, or reports that it was taken back.
	decide func() bool
	// missedFrom is where the last clock left off, or 0.
	missedFrom uint64
	// idleScan reports whether Ops wants its idle members looked for.
	idleScan  func() bool
	timerPass func(context.Context, uint64, func() bool) error
	checkPass func(ctx context.Context, now uint64, remaining func() time.Duration) (CheckPassReport, error)
	jobPass   func(context.Context, *Window, ports.Process, uint64, func() bool) (JobPassReport, error)
}

type MinuteReport struct {
	SchemaVersion    uint8           `json:"schemaVersion"`
	StartedAtMs      uint64          `json:"startedAtMs"`
	EndedAtMs        uint64          `json:"endedAtMs"`
	Jobs             JobPassReport   `json:"jobs"`
	Checks           CheckPassReport `json:"checks"`
	Digest           componentReport `json:"digest"`
	WorkspaceCapture componentReport `json:"workspaceCapture"`
	// IdleScan is absent unless Ops asked for it.
	IdleScan *componentReport `json:"idleScan,omitzero"`
	Complete bool             `json:"complete"`
	Stopped  bool             `json:"stopped"`
}

// Text is the state for a person, with the reason of a skipped duty.
func (r componentReport) Text() string {
	if r.Reason != "" {
		return "skipped: " + r.Reason
	}
	return r.State
}

type componentReport struct {
	State            string         `json:"state"`
	Reason           string         `json:"reason,omitzero"`
	Result           jsontext.Value `json:"result,omitzero"`
	Code             string         `json:"code,omitzero"`
	CleanupConfirmed *bool          `json:"cleanupConfirmed,omitzero"`
}

// componentUnconfirmed is the code of a child whose end is not proven.
const componentUnconfirmed = "TICK_COMPONENT_UNCONFIRMED"

var errClockChildCleanup = errors.New("Clock child cleanup could not be confirmed.")

func (c clockWork) isEnding() bool { return c.ending != nil && c.ending() }

func (c clockWork) run(ctx context.Context, foreground bool, emit func(MinuteReport) error) (bool, error) {
	first := c.time.now()
	window, err := NewWindow(first.wallMs, foreground)
	if err != nil {
		return false, err
	}
	if c.missedFrom != 0 {
		window.previous = int64(c.missedFrom)
	}
	beat := &heartbeat{time: c.time, lease: c.lease, last: first}
	var previous uint64
	for ctx.Err() == nil && !(c.isEnding() && (c.decide == nil || c.decide())) {
		start := c.time.now()
		if start.wallMs == 0 || !core.ValidJSSafeInteger(start.wallMs) {
			return false, ErrInvalid
		}
		if !window.BeginMinute(start.wallMs) {
			if err := beat.keep(); err != nil {
				return false, err
			}
			if err := c.time.wait(ctx, start.elapsed+time.Second); err != nil && ctx.Err() == nil {
				return false, err
			}
			continue
		}
		if err := beat.renew(start); err != nil {
			return false, err
		}
		// Members look idle right after a start or a long gap, so that minute has
		// no scan.
		steady := previous != 0 && start.wallMs-previous <= idleScanGap
		previous = start.wallMs
		report, err := c.minute(ctx, window, start, steady, beat)
		if err != nil {
			return false, err
		}
		if err := emit(report); err != nil {
			return false, err
		}
		if !foreground || report.Stopped {
			return report.Complete || report.Stopped, nil
		}
	}
	return true, nil
}

func (c clockWork) minute(parent context.Context, window *Window, start clockReading, steady bool, beat *heartbeat) (MinuteReport, error) {
	remaining := uint64(minuteMillis) - start.wallMs%uint64(minuteMillis)
	wallEnd := start.wallMs + remaining
	end := start.elapsed + time.Duration(remaining)*time.Millisecond
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	within := func() bool {
		at := c.time.now()
		return at.elapsed < end && at.wallMs < wallEnd && !c.isEnding()
	}
	runner := &minuteProcess{runner: c.runner, unconfirmed: c.cleanupUnconfirmed, cancel: cancel}
	report := MinuteReport{
		SchemaVersion: 1, StartedAtMs: start.wallMs,
		Jobs:             JobPassReport{Complete: true, Failures: []jobFailure{}},
		Checks:           CheckPassReport{Complete: true},
		WorkspaceCapture: componentReport{State: "not_started"},
	}
	var digest <-chan componentReport
	program, missing := c.extension("digest")
	report.Digest = missing
	if program != "" && ctx.Err() == nil && within() {
		result := make(chan componentReport, 1)
		digest = result
		spec := c.extensionSpec(program,
			[]string{"tick", "--component-lease", c.leaseToken, "--component-until-ms", strconv.FormatUint(wallEnd, 10)},
			end-c.time.now().elapsed+15*time.Second,
		)
		go func() { result <- runComponent(ctx, runner, spec) }()
	}
	var idle <-chan componentReport
	if steady && c.idleScan != nil && ctx.Err() == nil && within() && c.idleScan() {
		result := make(chan componentReport, 1)
		idle = result
		if program, missing := c.extension("ops"); program == "" {
			result <- missing
		} else {
			spec := c.extensionSpec(program, []string{"squad", "cron", DutyIdleScan, "--json"}, idleScanLimit)
			go func() { result <- runComponent(ctx, runner, spec) }()
		}
	}
	// Keep the heartbeat and scheduled jobs independent of timer delivery.
	var timers chan error
	if digest != nil && c.timerPass != nil && ctx.Err() == nil && within() {
		timers = make(chan error, 1)
		timerCtx, stop := context.WithTimeout(ctx, end-c.time.now().elapsed)
		go func() {
			defer stop()
			timers <- c.timerPass(timerCtx, start.wallMs, within)
		}()
	}
	// A slow check must not delay messages, so checks have their own lane.
	var checks chan error
	if c.checkPass != nil && ctx.Err() == nil && within() {
		checks = make(chan error, 1)
		go func() {
			var err error
			report.Checks, err = c.checkPass(ctx, start.wallMs, func() time.Duration {
				if c.isEnding() {
					return 0
				}
				return end - c.time.now().elapsed
			})
			checks <- err
		}()
	}
	work := make(chan error, 1)
	go func() { work <- c.runMinuteWork(ctx, window, within, end, beat, runner, &report) }()
	err := await(beat, work, cancel)
	if err != nil {
		cancel()
	}
	if digest != nil {
		report.Digest = await(beat, digest, cancel)
	}
	if idle != nil {
		report.IdleScan = new(await(beat, idle, cancel))
	}
	if timers != nil {
		if timerErr := await(beat, timers, cancel); timerErr != nil && parent.Err() == nil && report.Digest.State != "failed" {
			report.Digest.State = "failed"
			report.Digest.Code = "DIGEST_TIMER_FAILED"
		}
	}
	if checks != nil {
		if checkErr := await(beat, checks, cancel); checkErr != nil && parent.Err() == nil {
			report.Checks.Complete = false
			report.Checks.Code = jobFailureCode(checkErr)
			if err == nil && (errors.Is(checkErr, ErrLeaseLost) || errors.Is(checkErr, errSchemaChanged)) {
				err = checkErr
			}
		}
	}
	if runner.cleanupFailed.Load() {
		return report, errClockChildCleanup
	}
	if err = cmp.Or(err, beat.failed()); err != nil {
		return report, err
	}
	report.EndedAtMs = c.time.now().wallMs
	report.Stopped = parent.Err() != nil
	report.Complete = report.Jobs.Complete && report.Checks.Complete && report.Digest.State != "failed" && report.WorkspaceCapture.State != "failed" &&
		(report.IdleScan == nil || report.IdleScan.State != "failed")
	return report, nil
}

func (c clockWork) runMinuteWork(ctx context.Context, window *Window, within func() bool, until time.Duration, beat *heartbeat, runner *minuteProcess, report *MinuteReport) error {
	if c.workspaceCapture && ctx.Err() == nil && within() {
		if err := c.lease.Verify(); err != nil {
			return err
		}
		report.WorkspaceCapture = runComponent(ctx, runner, c.componentSpec([]string{"api"},
			[]byte(`{"version":1,"operation":"workspace.capture","input":{}}`), 5*time.Second))
	}
	// The pass asks before each job, so many slow ones do not look like a hang.
	beating := func() bool { return beat.keep() == nil && within() }
	for ctx.Err() == nil && beating() {
		part, err := c.jobPass(ctx, window, runner, c.time.now().wallMs, beating)
		if err := beat.failed(); err != nil {
			return err
		}
		if err != nil {
			if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
				break
			}
			return err
		}
		report.Jobs.merge(part)
		if err := c.lease.Verify(); err != nil {
			return err
		}
		if err := c.time.wait(ctx, min(c.time.now().elapsed+time.Second, until)); err != nil && ctx.Err() == nil {
			return err
		}
	}
	return beat.failed()
}

func (c clockWork) componentSpec(args []string, input []byte, timeout time.Duration) ports.ProcessSpec {
	return ports.ProcessSpec{
		Path: c.executable, Env: c.env, Args: args, Stdin: input, Timeout: timeout,
		MaxOut: 1024 * 1024, MaxStderr: 8192,
	}
}

// extension names a program of the installation that runs this clock. PATH is
// never asked. Without the program its duty is skipped, and the report says why.
func (c clockWork) extension(name string) (string, componentReport) {
	program, installed := extcmd.Installed(c.extensions, name)
	if !installed {
		return "", componentReport{State: "not_installed", Reason: filepath.Base(program) + " is not installed in " + filepath.Dir(program)}
	}
	return program, componentReport{State: "not_started"}
}

func (c clockWork) extensionSpec(program string, args []string, timeout time.Duration) ports.ProcessSpec {
	spec := c.componentSpec(args, nil, timeout)
	spec.Path, spec.Env = program, c.extensionEnv
	return spec
}

type minuteProcess struct {
	runner        ports.Process
	unconfirmed   func(error) bool
	cancel        context.CancelFunc
	cleanupFailed atomic.Bool
}

func (p *minuteProcess) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	if err := ctx.Err(); err != nil {
		return ports.Bounded{}, err
	}
	output, err := p.runner.Run(ctx, spec)
	if err != nil && p.unconfirmed(err) {
		p.cleanupFailed.Store(true)
		p.cancel()
		return output, errClockChildCleanup
	}
	return output, err
}

func runComponent(ctx context.Context, runner ports.Process, spec ports.ProcessSpec) componentReport {
	output, err := runner.Run(ctx, spec)
	if err != nil || output.ExitCode != 0 || output.Truncated {
		confirmed := !errors.Is(err, errClockChildCleanup)
		return componentReport{State: "failed", Code: componentUnconfirmed, CleanupConfirmed: &confirmed}
	}
	if len(output.Stdout) == 0 {
		return componentReport{State: "completed"}
	}
	result := jsontext.Value(output.Stdout)
	if !result.IsValid() {
		return componentReport{State: "failed", Code: "TICK_PROTOCOL_INVALID"}
	}
	return componentReport{State: "completed", Result: result}
}
