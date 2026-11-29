package core

// HookUsageTarget fences a queued Stop through optional usage collection.
type HookUsageTarget struct {
	EventID            HookEventID
	Batch              *string
	Provisional        bool
	BindingFingerprint string
	Usage              RuntimeUsageTarget
	WakeEndedAtMs      *uint64
}
