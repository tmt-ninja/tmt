package core

// RequestRef is an exact ID or a user-supplied prefix to resolve uniquely.
type RequestRef string

type SendNowAlready string

const (
	SendNowAlreadyDelivered SendNowAlready = "delivered"
	SendNowAlreadyWorking   SendNowAlready = "working"
)

type WakeState string

// WakeQuestion is transport evidence only. The settlement writer exchanges
// it for a due item and WakeUnavailable together. It is never stored.
const WakeQuestion WakeState = "member_question"

const (
	WakeNotAttempted WakeState = "not_attempted"
	WakeClaimed      WakeState = "claimed"
	WakeSent         WakeState = "sent"
	WakeUnavailable  WakeState = "unavailable"
	WakeUncertain    WakeState = "uncertain"
)

func (s WakeState) Valid() bool {
	return s == WakeNotAttempted || s == WakeClaimed || s == WakeSent || s == WakeUnavailable || s == WakeUncertain
}

func (s WakeState) IsSettlement() bool {
	return s == WakeSent || s == WakeUnavailable || s == WakeUncertain
}

// WakeClaimGeneration is issued by the service that owns the committed claim.
type WakeClaimGeneration [16]byte

type AdvisoryWakeClaim struct {
	State WakeState
	Proof *AdvisoryWakeProof
}

type AdvisoryWakeProof struct {
	RequestID   RequestID
	RecipientID IdentityID
	Generation  WakeClaimGeneration
}

type SendNowRelease struct {
	RequestID   RequestID
	RecipientID IdentityID
	Already     *SendNowAlready
}

type ReleasedWakeQuery struct {
	RequestID         RequestID
	RecipientID       IdentityID
	ReceiptDeadlineMs *uint64
	// NoReply claims a queued announcement. Every other claim refuses one.
	NoReply bool
	// SendNow is the claim of a release that a person or the sender asked for.
	// It carries a message for as long as Core accepts an answer to it.
	SendNow bool
}

// Kind is the only request kind this claim may wake.
func (q ReleasedWakeQuery) Kind() RequestKind {
	if q.NoReply {
		return RequestKindAnnouncement
	}
	return RequestKindRequest
}

type ReleasedWakeClaim struct {
	MemberQuestion bool
	Claimed        bool
	State          WakeState
	DigestUntilMs  *uint64
	Generation     *WakeClaimGeneration
}

type ReleasedWakeProof struct {
	RequestID   RequestID
	RecipientID IdentityID
	Generation  WakeClaimGeneration
}

type RequestThreadRoot struct {
	RequestID RequestID
	Text      *string
}

type ReleasedWakePayload struct {
	RemoteDevice string `json:"-"`
	Attempt      RequestAttempt
	Message      string
	SenderName   string
	ThreadRoot   *RequestThreadRoot
}

type ReleasedWakeSettlement struct {
	Proof   ReleasedWakeProof
	Outcome WakeState
}
