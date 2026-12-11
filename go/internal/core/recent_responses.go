package core

// RecentResponseQuery reads retained provider finals before an exclusive
// sequence cursor. NowMs is the caller's observation time.
type RecentResponseQuery struct {
	IdentityID IdentityID
	Limit      uint64
	Before     *uint64
	NowMs      uint64
}

type RecentResponseItem struct {
	Sequence, EndedMs, OriginalBytes uint64
	Text, Provider                   string
	Truncated                        bool
	SessionID, InputBatchID          *string
	RequestID                        *RequestID
}

type RecentResponsePage struct {
	Items                        []RecentResponseItem
	NextBefore, DroppedThroughMs *uint64
	RememberedDriver             *DriverName
}
