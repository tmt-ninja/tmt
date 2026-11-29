package ports

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// RequestNoticeService owns durable hints. Callers verify processes and send
// advisory notices outside transactions.
type RequestNoticeService interface {
	EnableNotifications(context.Context, core.RequestID, core.NotificationPolicy) error
	// EnqueueWithNotifications publishes policy with the inbox attempt unless Digest holds it.
	EnqueueWithNotifications(context.Context, core.PrepareRequest, core.NotificationPolicy) (core.PreparedRequest, error)
	ReadNotification(context.Context, core.RequestID) (*core.RequestNotification, error)
	FinishWaitWithHint(ctx context.Context, attemptID core.AttemptID, delivered bool) (*core.OriginatorHint, error)
	ClaimTimeoutHint(context.Context, core.RequestID) (*core.OriginatorHint, error)
	SettleHint(context.Context, core.OriginatorHint, core.WakeState) error
	ReadNoticeContext(ctx context.Context, id core.RequestID, withReply bool) (*core.NoticeContext, error)
	// ResolveAnswerNoticeTarget selects without writing. Pin that ID in AnswerWithHint
	// before relying on the caller-proved GoneWaiter.
	ResolveAnswerNoticeTarget(context.Context, core.AnswerRequest) (core.RequestID, error)
	SubmitResponseWithHint(context.Context, core.SubmitResponse, *core.GoneWaiter) (core.FinalResponse, *core.OriginatorHint, error)
	AnswerWithHint(context.Context, core.AnswerRequest, *core.GoneWaiter) (core.AnswerResult, *core.OriginatorHint, error)
}
