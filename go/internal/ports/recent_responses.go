package ports

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// RecentResponseReader reads retained provider finals and coverage without
// refreshing, acknowledging, or pruning history.
type RecentResponseReader interface {
	ReadRecentResponses(context.Context, core.RecentResponseQuery) (core.RecentResponsePage, error)
}
