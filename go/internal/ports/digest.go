package ports

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// DigestPromptHandoffStore reads and confirms the exact checklist referenced by a prompt hook,
// and claims the quiet replies that go along with any other prompt.
type DigestPromptHandoffStore interface {
	DigestClaimStore
	ReadDigestPromptHandoff(context.Context, core.DigestChecklistQuery) (core.DigestPromptHandoffPage, error)
	// ConfirmDigestPromptHandoff reports whether this call confirmed the checklist.
	ConfirmDigestPromptHandoff(context.Context, core.DigestPromptHandoff) (bool, error)
}

// DigestClaimStore previews, seals, reads and settles one checklist.
type DigestClaimStore interface {
	ClaimableItems(context.Context, core.DigestClaimableQuery) (core.DigestChecklistPage, error)
	Claim(context.Context, core.DigestClaim) (*core.DigestChecklist, error)
	ReadChecklist(context.Context, core.DigestChecklistQuery) (core.DigestChecklistPage, error)
	Settle(context.Context, core.DigestSettlement) (bool, error)
}

// DigestStore owns canonical checklist reads and transaction-scoped admission.
// Host readiness, rendering and delivery belong to callers.
type DigestStore interface {
	MemberQuestions
	DigestPromptHandoffStore
	ReadPolicies(context.Context, core.DigestIdentityQuery) ([]core.DigestPolicyView, error)
	WritePolicy(context.Context, core.DigestPolicyWrite) (core.DigestPolicyView, error)
	ReadStats(context.Context, core.DigestIdentityQuery) ([]core.DigestStats, error)
	MarkDue(context.Context, core.DigestDueQuery) (core.DigestDue, error)
	ReadHistory(context.Context, core.DigestChecklistQuery) (core.DigestHistoryPage, error)
	// DigestIdleBinding reports saved eligibility and leaves host verification to the caller.
	DigestIdleBinding(context.Context, core.IdentityID) (*core.DigestLaunchFence, error)
	// DigestFirstTurnBinding reports a resumed Codex that TMT started and that
	// has begun no turn. The caller verifies its host and its empty input line.
	DigestFirstTurnBinding(context.Context, core.IdentityID) (*core.DigestLaunchFence, error)
	SettleDigestWakeLine(context.Context, core.DigestSettlement) (bool, error)
	// DigestHandoffMissed reports that the latest idle delivery never reached a prompt hook.
	DigestHandoffMissed(context.Context, core.IdentityID) (bool, error)
	// ReleaseMissedDigest returns unconfirmed idle items to the held pool without claiming them.
	ReleaseMissedDigest(context.Context, core.IdentityID, uint64) error
	StartDigestReplyCapture(context.Context, core.RequestID, string, uint64) (bool, error)
	SyncReceiving(context.Context, core.DigestReceivingWrite) (uint64, error)
}

// DigestLearningStore records advisory evidence on an exact admitted launch.
type DigestLearningStore interface {
	RecordDigestOutcome(context.Context, core.HookCaptureLaunch, core.DriverName, core.DigestLearningOutcome) (changed bool, err error)
}
