package ports

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// UsageStore reads retained usage evidence. Each result uses one snapshot.
type UsageStore interface {
	ConsumptionHistory(context.Context, core.ConsumptionHistoryQuery) (core.ConsumptionHistoryPage, error)
	RetiredWithRollup(context.Context, core.RetiredRollupQuery) (core.RetiredRollupPage, error)
	WakeTurns(context.Context, core.WakeTurnQuery) (core.WakeTurnPage, error)
}

// RuntimeUsageStore fences provider collection without holding a transaction
// during source or host reads.
type RuntimeUsageStore interface {
	ReadRuntimeUsageTarget(context.Context, core.IdentityID) (*core.RuntimeUsageTarget, error)
	// RememberRuntimeUsageSource records an admitted locator without sampling.
	// A nil locator preserves a locator already stored for the same source key.
	RememberRuntimeUsageSource(ctx context.Context, expected core.RuntimeUsageTarget, locator *string) (bool, error)
	CommitRuntimeUsage(context.Context, core.RuntimeUsageObservation) (bool, error)
}
