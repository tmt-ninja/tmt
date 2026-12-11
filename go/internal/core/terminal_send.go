package core

// TerminalSendState is the durable state of one line awaiting a person's answer.
type TerminalSendState string

const (
	TerminalSendPending TerminalSendState = "pending"
	TerminalSendAllowed TerminalSendState = "allowed"
	TerminalSendTyped   TerminalSendState = "typed"
	TerminalSendDenied  TerminalSendState = "denied"
	TerminalSendExpired TerminalSendState = "expired"
	TerminalSendFailed  TerminalSendState = "failed"
)

func (s TerminalSendState) Valid() bool {
	switch s {
	case TerminalSendPending, TerminalSendAllowed, TerminalSendTyped, TerminalSendDenied, TerminalSendExpired, TerminalSendFailed:
		return true
	default:
		return false
	}
}

// NewTerminalSend is the actual line and endpoint, separate from the request
// shown to the person.
type NewTerminalSend struct {
	TerminalID       string
	MemberIdentityID IdentityID
	SenderIdentityID IdentityID
	Line             string
}

// TerminalSend retains the exact line and the durable answer to its request.
type TerminalSend struct {
	RequestID        RequestID
	TerminalID       string
	MemberIdentityID IdentityID
	SenderIdentityID IdentityID
	Line             string
	CreatedAtMs      uint64
	ExpiresAtMs      uint64
	State            TerminalSendState
	SettledAtMs      *uint64
	Failure          *string
	AnsweredVia      *string
}

// TerminalSendTyping is the result of typing after Allow. Nil Failure means
// the line was typed. The names describe the terminal as the person saw it.
type TerminalSendTyping struct {
	Member, Terminal string
	Failure          *string
}
