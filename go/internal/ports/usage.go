package ports

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// UsageChangesReader reads a cursor and its active identity changes together.
type UsageChangesReader interface {
	ReadUsageChanges(ctx context.Context, since uint64) (core.UsageChangesPage, error)
}

// UsageStore reads retained usage evidence. Each result uses one snapshot.
type UsageStore interface {
	ConsumptionHistory(context.Context, core.ConsumptionHistoryQuery) (core.ConsumptionHistoryPage, error)
	RetiredWithRollup(context.Context, core.RetiredRollupQuery) (core.RetiredRollupPage, error)
	WakeTurns(context.Context, core.WakeTurnQuery) (core.WakeTurnPage, error)
}

// RuntimeUsageStore fences provider collection without holding a transaction
// during source or host reads.
type RuntimeUsageStore interface {
	// Live Codex targets also carry one snapshot of family progress and other
	// bound source sessions. Family writes commit with the admitted sample.
	ReadRuntimeUsageTarget(context.Context, core.IdentityID) (*core.RuntimeUsageTarget, error)
	// RememberRuntimeUsageSource records an admitted locator without sampling.
	// A nil locator preserves a locator already stored for the same source key.
	RememberRuntimeUsageSource(ctx context.Context, expected core.RuntimeUsageTarget, locator *string) (bool, error)
	CommitRuntimeUsage(context.Context, core.RuntimeUsageObservation) (bool, error)
	// HandoverPending is native has_pending (storage/requests/turns.rs
	// :23-35): whether a request handed to the identity inside the bound
	// window before nowMs has no turn yet. Only a prompt's usage reading
	// asks it; it is no part of a target or of its fence.
	HandoverPending(ctx context.Context, id core.IdentityID, nowMs uint64) (bool, error)
}

// HookUsageStore brackets Stop telemetry with current-turn evidence.
type HookUsageStore interface {
	// ReadHookUsageTarget takes the queued event's coordinates, with final
	// text and transcript omitted. A nil target is a stale or inapplicable Stop.
	ReadHookUsageTarget(context.Context, core.HookCaptureEvent) (*core.HookUsageTarget, error)
	// CommitHookUsage takes a nil sample when there was no read, or a sample
	// with nil Reading when consented collection observed no counters.
	CommitHookUsage(context.Context, core.HookUsageTarget, *core.RuntimeUsageObservation) (bool, error)

	// ReadDirectUsageOnlyHookTarget takes a prepared turnless Stop's
	// coordinates when its queue is definitely unavailable. Native skips
	// capture and reads the current batch without a receipt
	// (provider_hook_command.rs:586–604, :619–623, :648–683).
	ReadDirectUsageOnlyHookTarget(context.Context, core.HookCaptureEvent) (*core.RuntimeUsageTarget, error)
	// CommitDirectUsageOnlyHookSample rechecks that event and the sampled
	// target. It records telemetry without a capture receipt or wake end
	// (provider_hook_command.rs:586–604, :619–623, :648–683).
	CommitDirectUsageOnlyHookSample(context.Context, core.HookCaptureEvent, core.RuntimeUsageObservation) (bool, error)
}
