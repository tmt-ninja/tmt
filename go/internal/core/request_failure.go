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
	Sending         *OrchEffectiveField[OrchSending] // Policy evidence for a rejected talk route.
	Input           *InputLocation                   // Where a refused input document is wrong.
}

// InputLocation names the field, or the position when no field applies, that
// made an operation refuse its input before changing anything.
type InputLocation struct {
	Field    string
	Position *InputPosition
}

// InputPosition is a one-based line and character column.
type InputPosition struct {
	Line, Column int
}

func (f *RequestFailure) Error() string {
	return f.Message
}
