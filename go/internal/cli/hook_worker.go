package cli

import (
	"context"
	"io"
	"strconv"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

const (
	// hookCaptureBound is native HOOK_CAPTURE_BOUND: the capture budget plus
	// the subprocess owner's CLEANUP_TIMEOUT (process.rs, 1 s).
	hookCaptureBound = workspace.CaptureBudget + time.Second
	// hookCaptureReserve is native HOOK_RESERVE.
	hookCaptureReserve = 200 * time.Millisecond
)

// hookWorkerDuration is native invocation::hook_worker_duration: the given
// budget, defaulting to and capped at MAXIMUM_HOOK_WORK_BUDGET_MS.
func hookWorkerDuration(raw string) time.Duration {
	limit := uint64(hookBudget.Milliseconds())
	ms := limit
	if raw != "" {
		if value, err := strconv.ParseUint(raw, 10, 64); err == nil {
			ms = min(value, limit)
		}
	}
	return time.Duration(ms) * time.Millisecond
}

// hookReportFailed names the reports that carry native execute's Err output.
func hookReportFailed(report output.Report) bool {
	switch report := report.(type) {
	case hookBudgetReport, codexHookReport:
		return true
	case piHookReport:
		return report.unavailable
	}
	return false
}

// hookReportContext is the raw context a successful callback publishes,
// before the parent substitutes the provider's empty hook output.
func hookReportContext(report output.Report) string {
	switch report := report.(type) {
	case hookReport:
		return report.context
	case piHookReport:
		return report.context
	}
	return ""
}

// hookObservation is native workspace_hook::Observation::encode, in its
// preserve_order field order.
type hookObservation struct {
	Version   int                   `json:"version"`
	Context   string                `json:"context"`
	Workspace *hookObservationServe `json:"workspace"`
}

type hookObservationServe struct {
	Host   string `json:"host"`
	ID     string `json:"id"`
	Socket string `json:"socket"`
	PID    uint64 `json:"pid"`
	Start  string `json:"start"`
}

// runHookWorker is native execute with worker=true: a success writes the
// encoded Observation and exits 0; a failure writes nothing on stdout, the
// lifecycle line on stderr unless a turn ended, and exits 1. Go observes in
// process, so there is no probe group to abort.
func (app application) runHookWorker(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) int {
	run := app.observeHook(ctx, root, inv, true)
	if run.failed {
		writeHookStorageDiagnostic(stderr, run.writeFailure)
		if !run.turnEnd {
			_, _ = io.WriteString(stderr, flavor.Binary+": lifecycle context unavailable; continuing without context.\n")
		}
		return 1
	}
	observation := hookObservation{Version: 1, Context: hookReportContext(run.report)}
	if server := run.workspace; server != nil {
		observation.Workspace = &hookObservationServe{Host: server.Host, ID: server.ID, Socket: server.Socket,
			PID: server.PID, Start: server.StartTime}
	}
	body, err := output.Marshal(observation)
	if err != nil {
		return 1
	}
	_, _ = stdout.Write(body)
	return 0
}

// hookCaptureAllowed is native workspace::hook_capture_allowed in whole
// milliseconds: the remainder must exceed the capture bound plus its reserve.
func hookCaptureAllowed(remaining time.Duration) bool {
	return remaining.Milliseconds() > (hookCaptureBound + hookCaptureReserve).Milliseconds()
}

func (app application) publishHookParent(run hookRun, jsonMode bool, stdout, stderr io.Writer) int {
	if run.failed {
		writeHookStorageDiagnostic(stderr, run.writeFailure)
	}
	if run.reminderOmitted != "" && app.hookDebug() {
		writeHookStorageDiagnostic(stderr, run.reminderOmitted)
	}
	return publish(stdout, stderr, run.report, jsonMode)
}

// runHookParent publishes the provider-facing result, then, for an admitted
// observation, takes native workspace_hook::publish's advisory capture only
// when the remaining budget leaves the capture bound and its reserve.
func (app application) runHookParent(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) int {
	run := app.observeHook(ctx, root, inv, false)
	status := app.publishHookParent(run, inv.json, stdout, stderr)
	if run.failed || run.workspace == nil {
		return status
	}
	if !hookCaptureAllowed(time.Until(run.publication)) {
		return status
	}
	var client tmux.Client
	if run.workspace.Host == "tmux" {
		if app.tmux == nil {
			return status
		}
		current, err := app.tmux()
		if err != nil {
			return status
		}
		client = current
	}
	limit := time.Now().Add(workspace.CaptureBudget)
	if run.publication.Before(limit) {
		limit = run.publication
	}
	bound, cancel := context.WithDeadline(context.WithoutCancel(ctx), limit)
	defer cancel()
	_, _ = workspace.CaptureHook(bound, root, *run.workspace, uint64(time.Now().UnixMilli()), client)
	return status
}
