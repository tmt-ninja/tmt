package cli

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"os"
	"strconv"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const hookPublicationReserve = 600 * time.Millisecond
const hookDigestHandoffLimit = claude.StopDigestLimit*6 + 4096

// hookDigestHandoff is private output from a worker. It cannot be published
// until the supervisor independently proves the launch and the active attempt.
type hookDigestHandoff struct {
	Launch         core.HookCaptureLaunch   `json:"launch"`
	ChecklistID    core.DigestChecklistID   `json:"checklist_id"`
	AttemptToken   core.DigestAttemptToken  `json:"attempt_token"`
	Digest         string                   `json:"digest"`
	ReminderResult string                   `json:"reminder_result,omitempty"`
	Runtime        *core.ProcessIncarnation `json:"runtime,omitempty"`
	Session        string                   `json:"session,omitempty"`
}

func validDigestHookLaunch(launch core.HookCaptureLaunch) bool {
	return core.ValidUUID(string(launch.IdentityID)) && core.ValidUUID(string(launch.BindingID)) &&
		validHookIncarnation(core.ProcessIncarnation{PID: launch.OwnerPID, StartIdentity: launch.OwnerStart})
}

func (h hookDigestHandoff) valid(launch *core.HookCaptureLaunch) bool {
	return validDigestHookLaunch(h.Launch) && (launch == nil || h.Launch == *launch) &&
		core.ValidUUID(string(h.ChecklistID)) && core.ValidUUID(string(h.AttemptToken)) &&
		(h.ReminderResult == "" || h.ReminderResult == "attached" || h.ReminderResult == "no_space") &&
		len(h.Digest) > 0 && len(h.Digest) <= claude.StopDigestLimit
}

// The private report has at most one outcome. An empty report is evidence of
// a boundary with due references and does not grant any delivery authority.
type hookDigestWorkerResult struct {
	handoff *hookDigestHandoff
	empty   hookDigestEmpty
	refusal hookDigestRefusal
}

func (r hookDigestWorkerResult) learningOutcome() core.DigestLearningOutcome {
	switch {
	case r.refusal != "":
		return core.DigestLearningOutcome{Kind: core.DigestLearningRefused, Name: string(r.refusal)}
	case r.empty != "":
		return core.DigestLearningOutcome{Kind: core.DigestLearningEmpty, Name: string(r.empty)}
	default:
		return core.DigestLearningOutcome{}
	}
}

type hookDigestEmpty string

const (
	digestActiveClaim    hookDigestEmpty = "active_claim"
	digestDueUnclaimable hookDigestEmpty = "due_unclaimable"
	digestClaimNothing   hookDigestEmpty = "claim_nothing"
)

type hookDigestRefusal string

const (
	digestWorkerSpawn       hookDigestRefusal = "worker_spawn"
	digestWorkerTimeout     hookDigestRefusal = "worker_timeout"
	digestWorkerStderr      hookDigestRefusal = "worker_stderr"
	digestWorkerExit        hookDigestRefusal = "worker_exit"
	digestWorkerSignal      hookDigestRefusal = "worker_signal"
	digestWorkerIO          hookDigestRefusal = "worker_io"
	digestWorkerOutputLimit hookDigestRefusal = "worker_output_limit"
	digestLaunchArgument    hookDigestRefusal = "launch:argument"
	digestHandoffInvalid    hookDigestRefusal = "handoff_invalid"
)

// Only the fixed tokens admitted by SessionLearningDigestStop::from_worker
// may cross from failed-child stderr. Supervisor-only tokens are excluded.
func digestRefusalFromWorker(stderr []byte) hookDigestRefusal {
	name := hookDigestRefusal(stderr)
	switch name {
	case "capture_failed",
		digestLaunchArgument, "launch:host", "launch:caller", "launch:caller_probe",
		"launch:binding", "launch:process", "launch:session", "launch:remembered",
		"launch:endpoint", "launch:owner", "launch:owner_probe", "launch:owner_not_live", "launch:deadline",
		"launch:caller:config", "launch:caller:host", "launch:caller:pane",
		"launch:caller:storage", "launch:caller:storage_busy", "launch:caller:process",
		"launch:continuation:owner_probe", "launch:continuation:open:error", "launch:continuation:open:busy",
		"launch:continuation:write:error", "launch:continuation:write:busy",
		"launch:continuation:close:error", "launch:continuation:close:busy",
		"launch:continuation:read:error", "launch:continuation:read:busy",
		"worker:config", "worker:serialize", "worker:output",
		"worker:open:error", "worker:open:busy", "worker:ingest:error", "worker:ingest:busy",
		"worker:fitting:error", "worker:fitting:busy", "worker:claim:error", "worker:claim:busy",
		"worker:render:error", "worker:render:busy", "worker:close:error", "worker:close:busy":
		return name
	default:
		return ""
	}
}

func (r hookDigestRefusal) Error() string { return string(r) }

func reportDigestWorkerFailure(stderr io.Writer, err error) int {
	var refusal hookDigestRefusal
	if errors.As(err, &refusal) && digestRefusalFromWorker([]byte(refusal)) != "" {
		_, _ = io.WriteString(stderr, string(refusal))
	}
	return 1
}

// digestInactiveMarker requires an observed empty or competing marker on the same live pane.
func digestInactiveMarker(identity core.Identity, binding core.Binding, probe core.EndpointProbe) bool {
	if len(probe.Panes) != 1 {
		return false
	}
	pane := probe.Panes[0]
	if pane.Incarnation == nil || binding.PaneIncarnation == nil || *pane.Incarnation != *binding.PaneIncarnation ||
		!validHookIncarnation(core.ProcessIncarnation{PID: pane.PID, StartIdentity: *pane.Incarnation}) {
		return false
	}
	state, _ := core.EvaluateBinding(identity, &binding, probe)
	if state != core.BindingMarkerMismatch {
		return false
	}
	marker := pane.Marker
	if marker == nil {
		return pane.MarkerEmpty
	}
	if marker.IdentityID == binding.IdentityID && marker.BindingID == binding.ID ||
		marker.ServerID != binding.Server.ID || marker.PanePID != binding.PanePID ||
		!core.ValidUUID(string(marker.IdentityID)) || !core.ValidUUID(string(marker.BindingID)) {
		return false
	}
	name, err := core.ValidateExistingName(string(marker.Name))
	return err == nil && name.CanonicalName() == marker.CanonicalName
}

func digestTmuxCallerRefusal(ctx context.Context, probed bool, err error) error {
	unobserved := !probed && errors.Is(err, tmux.ErrCallerUnobserved)
	if !probed && !unobserved {
		return nil
	}
	deadline, bounded := ctx.Deadline()
	if ctx.Err() == context.DeadlineExceeded || bounded && !time.Now().Before(deadline) {
		return hookDigestRefusal("launch:deadline")
	}
	if unobserved {
		return hookDigestRefusal("launch:caller")
	}
	if errors.Is(err, errPinnedCallerPanePID) {
		return hookDigestRefusal("launch:caller:pane")
	}
	if err != nil && !tmux.IsCommandFailure(err) {
		return hookDigestRefusal("launch:caller_probe")
	}
	return nil
}

func digestContinuationOwnerProbeRefusal(ctx context.Context) hookDigestRefusal {
	if deadline, bounded := ctx.Deadline(); bounded && !time.Now().Before(deadline) {
		return hookDigestRefusal("launch:deadline")
	}
	return hookDigestRefusal("launch:continuation:owner_probe")
}

// Only a live observation of the same PID with a different valid start
// means reuse. Suspended, gone and zombie observations have their own result.
func digestOwnerRefusal(ctx context.Context, expected runtime.Incarnation, observation runtime.Observation, err error) error {
	deadline, bounded := ctx.Deadline()
	expired := bounded && !time.Now().Before(deadline)
	if err == nil {
		switch observation.State {
		case runtime.Alive:
			if observation.Incarnation.Same(expected) {
				if expired {
					return hookDigestRefusal("launch:deadline")
				}
				return ctx.Err()
			}
			if observation.Incarnation.PID == expected.PID && observation.Incarnation.Valid() {
				return hookDigestRefusal("launch:owner")
			}
		case runtime.Gone, runtime.Suspended, runtime.UnreapedZombie:
			return hookDigestRefusal("launch:owner_not_live")
		}
	}
	if expired {
		return hookDigestRefusal("launch:deadline")
	}
	return hookDigestRefusal("launch:owner_probe")
}

func digestCallerStorageRefusal(ctx context.Context, err error) hookDigestRefusal {
	if deadline, bounded := ctx.Deadline(); bounded && !time.Now().Before(deadline) {
		return hookDigestRefusal("launch:deadline")
	}
	if storage.IsBusy(err) {
		return hookDigestRefusal("launch:caller:storage_busy")
	}
	return hookDigestRefusal("launch:caller:storage")
}

func digestWorkerStageFailure(stage string, err error) hookDigestRefusal {
	if storage.IsBusy(err) {
		return hookDigestRefusal("worker:" + stage + ":busy")
	}
	return hookDigestRefusal("worker:" + stage + ":error")
}

type digestEmptyReport struct {
	Empty hookDigestEmpty `json:"digest_empty"`
}

func claimDigestWorkerChecklist(ctx context.Context, out *os.File, store ports.DigestStore,
	closeStore func() error, input digest.ClaimInput,
) (*digest.ClaimedChecklist, error) {
	claim, stage, err := digest.ClaimChecklistWithStage(ctx, store, input)
	if err != nil {
		if stage == digest.ChecklistClaim {
			var fence storage.DigestLaunchFenceFailure
			if errors.As(err, &fence) {
				switch fence {
				case storage.DigestLaunchBindingChanged:
					return nil, hookDigestRefusal("launch:binding")
				case storage.DigestLaunchRememberedChanged:
					return nil, hookDigestRefusal("launch:remembered")
				}
			}
			// A plain attempt conflict names no launch check.
			var failure *core.RequestFailure
			if errors.As(err, &failure) && failure.Code == "DIGEST_ATTEMPT_MISMATCH" {
				return nil, err
			}
		}
		return nil, digestWorkerStageFailure(string(stage), err)
	}
	if claim == nil {
		// Native digest.rs::empty_boundary uses advisory reads after the
		// existing attempt. Failure here holds silently and spends no claim.
		empty := digestWorkerEmptyBoundary(ctx, store, input.IdentityID, stage)
		if err := closeStore(); err != nil {
			return nil, digestWorkerStageFailure("close", err)
		}
		if empty != "" {
			data, err := json.Marshal(digestEmptyReport{Empty: empty})
			if err == nil {
				_, _ = process.WriteHandoff(ctx, out, data)
			}
		}
	}
	return claim, nil
}

func digestWorkerEmptyBoundary(ctx context.Context, store ports.DigestStore, id core.IdentityID,
	stage digest.ChecklistStage,
) hookDigestEmpty {
	query := core.DigestIdentityQuery{IdentityIDs: []core.IdentityID{id}, NowMs: hookNowMs()}
	views, err := store.ReadPolicies(ctx, query)
	if err != nil || len(views) != 1 || views[0].IdentityID != id || views[0].HeldCount == 0 {
		return ""
	}
	if views[0].ActiveChecklist != nil {
		return digestActiveClaim
	}
	query.NowMs = hookNowMs()
	stats, err := store.ReadStats(ctx, query)
	if err != nil || len(stats) != 1 || stats[0].IdentityID != id || stats[0].DueCount == 0 {
		return ""
	}
	if stage == digest.ChecklistClaim {
		return digestClaimNothing
	}
	return digestDueUnclaimable
}

func writeDigestWorkerHandoff(ctx context.Context, out *os.File, closeStore func() error, handoff hookDigestHandoff) error {
	// Native closes storage before encoding private handoff bytes. A failed
	// close leaves the sealed claim to the existing recovery path.
	if err := closeStore(); err != nil {
		return digestWorkerStageFailure("close", err)
	}
	data, err := json.Marshal(handoff)
	if err != nil {
		return hookDigestRefusal("worker:serialize")
	}
	if _, err := process.WriteHandoff(ctx, out, data); err != nil {
		return hookDigestRefusal("worker:output")
	}
	return nil
}

func digestWorkerRefusal(result ports.Bounded, runErr error) hookDigestRefusal {
	switch {
	case errors.Is(runErr, process.ErrChildNotStarted):
		return digestWorkerSpawn
	case errors.Is(runErr, context.DeadlineExceeded), errors.Is(runErr, context.Canceled):
		return digestWorkerTimeout
	case errors.Is(runErr, process.ErrOutputLimit), result.Truncated,
		len(result.Stdout) > hookDigestHandoffLimit, len(result.Stderr) > hookDigestHandoffLimit:
		return digestWorkerOutputLimit
	case runErr != nil:
		return digestWorkerIO
	case result.ExitCode != 0:
		if refusal := digestRefusalFromWorker(result.Stderr); refusal != "" {
			return refusal
		}
		// The bounded runner's WaitChild returns -1 for a signaled child.
		if result.ExitCode < 0 {
			return digestWorkerSignal
		}
		return digestWorkerExit
	case len(result.Stderr) != 0:
		return digestWorkerStderr
	default:
		return ""
	}
}

func decodeDigestWorkerOutput(stdout []byte, launch *core.HookCaptureLaunch) hookDigestWorkerResult {
	if len(stdout) == 0 {
		return hookDigestWorkerResult{}
	}
	var report digestEmptyReport
	strict := json.RejectUnknownMembers(true)
	if json.Unmarshal(stdout, &report, strict) == nil {
		switch report.Empty {
		case digestActiveClaim, digestDueUnclaimable, digestClaimNothing:
			return hookDigestWorkerResult{empty: report.Empty}
		}
	}
	var handoff hookDigestHandoff
	if json.Unmarshal(stdout, &handoff, strict) != nil || !handoff.valid(launch) {
		return hookDigestWorkerResult{refusal: digestHandoffInvalid}
	}
	return hookDigestWorkerResult{handoff: &handoff}
}

func runProviderDigestWorker(ctx context.Context, runner ports.Process, executable, provider string,
	env []string, payload []byte, launch *core.HookCaptureLaunch,
) hookDigestWorkerResult {
	deadline, ok := ctx.Deadline()
	if !ok {
		return hookDigestWorkerResult{refusal: digestWorkerTimeout}
	}
	workerDeadline := deadline.Add(-hookPublicationReserve)
	remaining := time.Until(workerDeadline).Milliseconds()
	if remaining <= 0 || ctx.Err() != nil {
		return hookDigestWorkerResult{refusal: digestWorkerTimeout}
	}
	args := []string{"__digest-hook", provider, "--worker", "--work-budget-ms", strconv.FormatInt(remaining, 10)}
	if launch == nil {
		args = append(args, "--discover-launch")
	} else {
		data, err := json.Marshal(launch)
		if err != nil {
			return hookDigestWorkerResult{refusal: digestLaunchArgument}
		}
		args = append(args, "--launch", string(data))
	}
	worker, cancel := context.WithDeadline(ctx, workerDeadline)
	defer cancel()
	result, err := runner.Run(worker, ports.ProcessSpec{
		Path: executable, Args: args, Env: env, Stdin: payload,
		Timeout: time.Duration(remaining) * time.Millisecond, MaxOut: hookDigestHandoffLimit,
	})
	if refusal := digestWorkerRefusal(result, err); refusal != "" {
		return hookDigestWorkerResult{refusal: refusal}
	}
	if worker.Err() != nil {
		return hookDigestWorkerResult{refusal: digestWorkerTimeout}
	}
	return decodeDigestWorkerOutput(result.Stdout, launch)
}

func decodeDigestHookLaunch(inv invocation) (*core.HookCaptureLaunch, bool) {
	raw, explicit := inv.options["launch"]
	if explicit == inv.has("discover-launch") {
		return nil, false
	}
	if !explicit {
		return nil, true
	}
	var launch core.HookCaptureLaunch
	if len(raw) > 2048 || json.Unmarshal([]byte(raw), &launch, json.RejectUnknownMembers(true)) != nil ||
		!validDigestHookLaunch(launch) {
		return nil, false
	}
	return &launch, true
}

func digestHookBudget(raw string) time.Duration {
	if raw == "" {
		return hookBudget
	}
	ms, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return 0
	}
	return time.Duration(min(ms, uint64(hookBudget.Milliseconds()))) * time.Millisecond
}
