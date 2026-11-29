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
