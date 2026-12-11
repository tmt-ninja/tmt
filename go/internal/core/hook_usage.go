package core

// HookUsageTarget fences a receipted Stop through optional usage collection.
type HookUsageTarget struct {
	EventID            HookEventID
	Batch              *string
	Provisional        bool
	BindingFingerprint string
	Usage              RuntimeUsageTarget
	WakeEndedAtMs      *uint64
	// AdoptedBatch is the current batch proved after a provisional direct
	// capture (native hook_queue/capture.rs:250–289). Batch still names the
	// original receipt coordinate. The adopted ID is part of the write fence.
	AdoptedBatch *string
}
