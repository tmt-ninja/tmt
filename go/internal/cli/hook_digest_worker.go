package cli

import (
	"context"
	"encoding/json/v2"
	"errors"
	"strconv"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const hookPublicationReserve = 600 * time.Millisecond
const hookDigestHandoffLimit = claude.StopDigestLimit*6 + 4096

// hookDigestHandoff is private output from a worker. It cannot be published
// until the supervisor independently proves the launch and the active attempt.
type hookDigestHandoff struct {
	Launch       core.HookCaptureLaunch   `json:"launch"`
	ChecklistID  core.DigestChecklistID   `json:"checklist_id"`
	AttemptToken core.DigestAttemptToken  `json:"attempt_token"`
	Digest       string                   `json:"digest"`
	Runtime      *core.ProcessIncarnation `json:"runtime,omitempty"`
	Session      string                   `json:"session,omitempty"`
}

func validDigestHookLaunch(launch core.HookCaptureLaunch) bool {
	return core.ValidUUID(string(launch.IdentityID)) && core.ValidUUID(string(launch.BindingID)) &&
		validHookIncarnation(core.ProcessIncarnation{PID: launch.OwnerPID, StartIdentity: launch.OwnerStart})
}

func (h hookDigestHandoff) valid(launch *core.HookCaptureLaunch) bool {
	return validDigestHookLaunch(h.Launch) && (launch == nil || h.Launch == *launch) &&
		core.ValidUUID(string(h.ChecklistID)) && core.ValidUUID(string(h.AttemptToken)) &&
		len(h.Digest) > 0 && len(h.Digest) <= claude.StopDigestLimit
}

// The private report has at most one outcome. An empty report is evidence of
// a boundary with due references and does not grant any delivery authority.
type hookDigestWorkerResult struct {
	handoff *hookDigestHandoff
	empty   hookDigestEmpty
	refusal hookDigestRefusal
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
	var report struct {
		Empty hookDigestEmpty `json:"digest_empty"`
	}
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
