package core

// HintKind selects the recorded one-shot originator notice.
type HintKind string

const (
	HintReply   HintKind = "reply"
	HintTimeout HintKind = "timeout"
)

func (kind HintKind) Valid() bool {
	return kind == HintReply || kind == HintTimeout
}

type NotificationPolicy struct {
	DeadlineMs uint64
	TimeoutMs  uint64
	Waiter     *ProcessIncarnation
}

type RequestNotification struct {
	Policy   NotificationPolicy
	Reply    WakeState
	Timeout  WakeState
	Observed bool
}

type OriginatorHint struct {
	RequestID    RequestID
	OriginatorID IdentityID
	RecipientID  *IdentityID
	Kind         HintKind
	TimeoutMs    uint64
}

// GoneWaiter pins the exact policy whose waiter the caller proved gone.
type GoneWaiter struct {
	RequestID RequestID
	Policy    NotificationPolicy
}

type NoticeContext struct {
	RecipientID   *IdentityID
	Prompt, Reply *string
	ResultID      RequestID
}

type ReplyNoticeBatchID string

type ReplyNoticeBatch struct {
	ID                       ReplyNoticeBatchID
	OriginatorID             IdentityID
	BindingID                BindingID
	DueMs, WindowMs, QuietMs uint64
	Worker                   *ProcessIncarnation
	Sending, Pending         bool
}

type ReplyNoticeQueue struct {
	Hint              OriginatorHint
	BindingID         BindingID
	Text              string
	WindowMs, QuietMs uint64
}

type ReplyNoticeFrame struct {
	RequestID RequestID
	Text      string
}

type ReplyNoticeSendKind string

const (
	ReplyNoticeReady   ReplyNoticeSendKind = "ready"
	ReplyNoticeWaiting ReplyNoticeSendKind = "waiting"
	ReplyNoticeLost    ReplyNoticeSendKind = "lost"
)

func (kind ReplyNoticeSendKind) Valid() bool {
	return kind == ReplyNoticeReady || kind == ReplyNoticeWaiting || kind == ReplyNoticeLost
}

type ReplyNoticeSendClaim struct {
	Kind     ReplyNoticeSendKind
	Frames   []ReplyNoticeFrame
	Blocking *ReplyNoticeBatch
}

// DirectNotice is a claimed originator hint, or without one a no-reply message
// queued for its recipient.
type DirectNotice struct {
	RecipientID IdentityID
	RequestID   RequestID
	Hint        *OriginatorHint
	// PaneInMode: somebody scrolls in the recipient's pane, so a request that
	// wants a reply is held too, not only an announcement.
	PaneInMode bool
}

type ReplyNoticeAdmission string

const (
	ReplyNoticeHeld          ReplyNoticeAdmission = "held"
	ReplyNoticeAdmissionLost ReplyNoticeAdmission = "lost"
	ReplyNoticeAdmitted      ReplyNoticeAdmission = "admitted"
)

func (admission ReplyNoticeAdmission) Valid() bool {
	return admission == ReplyNoticeHeld || admission == ReplyNoticeAdmissionLost || admission == ReplyNoticeAdmitted
}
