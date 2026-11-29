package ports

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// RequestHistoryReader observes one exact retained request at the supplied clock.
type RequestHistoryReader interface {
	ReadRequestHistoryDetail(ctx context.Context, requestID core.RequestID, nowMs uint64) (*core.RequestHistoryDetail, error)
}
