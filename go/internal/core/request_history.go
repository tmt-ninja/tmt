package core

type RequestHistoryDetail struct {
	OrchJobRequest
	Prompt      RequestHistoryPrompt
	KeepReply   bool
	Passthrough *RequestHistoryPassthrough
}

type RequestHistoryPromptStatus string

const (
	RequestHistoryPromptUnavailable RequestHistoryPromptStatus = "unavailable"
	RequestHistoryPromptExpired     RequestHistoryPromptStatus = "expired"
	RequestHistoryPromptRetained    RequestHistoryPromptStatus = "retained"
)

func (s RequestHistoryPromptStatus) Valid() bool {
	return s == RequestHistoryPromptUnavailable || s == RequestHistoryPromptExpired || s == RequestHistoryPromptRetained
}

type RequestHistoryPrompt struct {
	Status       RequestHistoryPromptStatus
	Message      *string
	MessageBytes *uint64
	ExpiresAtMs  *uint64
}

type RequestHistoryPassthroughState string

const (
	RequestHistoryPassthroughPending  RequestHistoryPassthroughState = "pending"
	RequestHistoryPassthroughBound    RequestHistoryPassthroughState = "bound"
	RequestHistoryPassthroughAnswered RequestHistoryPassthroughState = "answered"
	RequestHistoryPassthroughNoAnswer RequestHistoryPassthroughState = "no_answer"
)

func (s RequestHistoryPassthroughState) Valid() bool {
	return s == RequestHistoryPassthroughPending || s == RequestHistoryPassthroughBound ||
		s == RequestHistoryPassthroughAnswered || s == RequestHistoryPassthroughNoAnswer
}

type RequestHistoryPassthrough struct {
	State         RequestHistoryPassthroughState
	DeliveredAtMs uint64
	BoundAtMs     *uint64
	SettledAtMs   *uint64
	Folded        bool
	InputBatchID  *string
	Answer        *RequestHistoryPassthroughAnswer
}

type RequestHistoryPassthroughAnswer struct {
	Text             string
	Provider         string
	Truncated        bool
	EndedMs          uint64
	ResponseSequence *uint64
}
