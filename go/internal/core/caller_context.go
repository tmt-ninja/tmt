package core

// CallerContextSnapshot is the content-free request summary and optional role
// of a stored caller binding. The caller still verifies the live endpoint.
type CallerContextSnapshot struct {
	Identity      Identity
	Binding       Binding
	Role          *string
	RoleTruncated bool
	Originated    uint64
	// Incoming is what the inbox lists: the open requests and the unread announcements.
	Incoming uint64
	// Open counts the requests that still wait for this identity's reply, by
	// the inbox rule. OldestOpen holds the first few that were already shown.
	Open       uint64
	OldestOpen []OpenRequest
	// OpenCaptured counts the open requests whose reply the running turn records.
	OpenCaptured uint64
	// StartTextOwed is the provider session whose identity text its start
	// did not deliver.
	StartTextOwed *string
}

// OpenRequest is what a seat needs to answer a request it no longer remembers.
type OpenRequest struct {
	RequestID RequestID
	Sender    *Name
	Prompt    *string
	Receipt   Receipt
	// Captured means the running turn's final message is recorded as the reply.
	Captured bool
}
