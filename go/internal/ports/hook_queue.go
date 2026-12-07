package ports

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

type HookQueue interface {
	// The returned status governs replay, including when err is set. Unknown
	// publication must never cause an automatic retry or synchronous fallback.
	Enqueue(context.Context, core.HookCaptureEvent) (core.HookPublication, error)
	Next(context.Context) (*core.HookQueueEntry, error)
	NextUncommitted(context.Context, *core.IdentityID) (*core.HookQueueEntry, error)
	MarkCommitted(context.Context, core.HookEventID) error
	Acknowledge(context.Context, core.HookEventID) error
	TryClaim(context.Context) (HookQueueClaim, bool, error)
	// FinishIfEmpty consumes the claim only on the empty path, under the
	// queue writer. Callers may defer Close even if the claim was consumed.
	FinishIfEmpty(context.Context, HookQueueClaim) (bool, error)
	Close() error
}

type HookQueueClaim interface {
	Close() error
}

type CaptureStore interface {
	PrepareHookCapture(context.Context, HookCapturePreparation) (*core.HookCaptureEvent, error)
	CommitCapture(context.Context, core.HookCaptureEvent) (core.HookCaptureReceipt, error)
}

// HookCapturePreparation holds callback and process evidence verified outside SQLite.
type HookCapturePreparation struct {
	Expected        core.Binding
	Owner           core.ProcessIncarnation // Zero denotes an independently verified ownerless binding.
	Runtime         core.ProcessIncarnation
	Driver          core.DriverName
	ProviderSession string
	Turn, Model     *string
	Continuation    bool
	Interrupted     bool
	Final           *core.HookFinalText
	FollowUp        core.HookCaptureFollowUp
	// UsageOnly is native CaptureEvent::usage_only (hook_queue/capture.rs
	// :235-246): a Stop with no activity event keeps the capture's
	// coordinates and any real batch for its usage follow-up, and admits
	// neither a capture nor Idle.
	UsageOnly    bool
	ObservedAtMs uint64
	// CaptureSelectionFingerprint fences the selection without the current driver-state document.
	CaptureSelectionFingerprint string
}

// HookLearningStore applies native queued observer diagnostics to an exact
// existing launch. Its event coordinates omit final text and transcript.
type HookLearningStore interface {
	ReadHookLearningOwner(context.Context, core.HookCaptureEvent) (*core.ProcessIncarnation, error)
	// The worker proves the returned exact owner live before publishing.
	CommitHookLearning(context.Context, core.HookCaptureEvent, core.ProcessIncarnation) (bool, error)
}
