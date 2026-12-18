package ports

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// RequestNoticeService owns durable hints. Callers verify processes and send
// advisory notices outside transactions.
type RequestNoticeService interface {
	EnableNotifications(context.Context, core.RequestID, core.NotificationPolicy) error
	// EnqueueWithNotifications publishes policy with the inbox attempt; a Digest-held attempt keeps it without a waiter.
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
	// SubmitQuietResponseWithHint retains the first final's quietness across replay.
	SubmitQuietResponseWithHint(context.Context, core.SubmitResponse, *core.GoneWaiter) (core.FinalResponse, *core.OriginatorHint, error)
	AnswerWithHint(context.Context, core.AnswerRequest, *core.GoneWaiter) (core.AnswerResult, *core.OriginatorHint, error)
}

// ReplyNoticeBatchStore owns fixed windows and notice attempts. The caller
// proves any displaced worker Gone and sends only within its elected attempt.
type ReplyNoticeBatchStore interface {
	QueueReplyNotice(context.Context, core.ReplyNoticeQueue) (core.ReplyNoticeBatch, error)
	ReadReplyNoticeBatch(context.Context, core.ReplyNoticeBatchID) (*core.ReplyNoticeBatch, error)
	PendingReplyNoticeBatches(context.Context, core.BindingID) ([]core.ReplyNoticeBatch, error)
	ClaimReplyNoticeWorker(context.Context, core.ReplyNoticeBatch, core.ProcessIncarnation) (bool, error)
	ReleaseReplyNoticeSend(context.Context, core.ReplyNoticeBatch) (bool, error)
	ClaimReplyNoticeSend(context.Context, core.ReplyNoticeBatchID, core.ProcessIncarnation) (core.ReplyNoticeSendClaim, error)
	AdmitReplyNoticeFrame(context.Context, core.ReplyNoticeBatchID, core.ProcessIncarnation, core.RequestID) (core.ReplyNoticeAdmission, error)
	// Joined fallback is only for the same send after a registered transport
	// proves unsupported or definitely unsent.
	AdmitReplyNoticeFallback(context.Context, core.ReplyNoticeBatchID, core.ProcessIncarnation) (core.ReplyNoticeAdmission, error)
	// HoldDirectNotice makes a checklist item, due now, for a seat whose prompt
	// hook works. False changes nothing, and the caller types the text.
	HoldDirectNotice(context.Context, core.DirectNotice) (bool, error)
	// HoldReplyNoticeBatch is the same decision for a whole claimed batch.
	HoldReplyNoticeBatch(context.Context, core.ReplyNoticeBatchID, core.ProcessIncarnation) (bool, error)
	// DivertClaimedHint rechecks Digest for an existing immediate claim.
	DivertClaimedHint(context.Context, core.OriginatorHint) (core.ReplyNoticeAdmission, error)
	SettleReplyNoticeFrame(context.Context, core.ReplyNoticeBatchID, core.ProcessIncarnation, core.RequestID, core.WakeState) error
	SettleReplyNoticeBatch(context.Context, core.ReplyNoticeBatchID, core.ProcessIncarnation, core.WakeState) error
	FinishReplyNoticeBatch(context.Context, core.ReplyNoticeBatchID, core.ProcessIncarnation) error
}
