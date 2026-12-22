package core

// RequestFailure is an expected request rejection with a native command code,
// public-safe message, and process exit status. Unexpected repository errors
// remain separate so callers can render a sanitized fallback.
type RequestFailure struct {
	Code            string
	Message         string
	Status          int
	Reason          string
	Stage           string
	Suggestion      string
	CurrentRevision *uint64                          // Set by the attention writer on a revision conflict.
	Input           *OrchInputError                  // The field or position of a refused orchestration plan.
	Sending         *OrchEffectiveField[OrchSending] // Policy evidence for a rejected talk route.
}

func (f *RequestFailure) Error() string {
	return f.Message
}
