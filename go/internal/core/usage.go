package core

import "encoding/hex"

// UsageChangesPage reports a complete bounded delta at one usage cursor.
type UsageChangesPage struct {
	Usage       uint64
	Reset       bool
	IdentityIDs []IdentityID
}

type ConsumptionHistoryQuery struct {
	IdentityIDs       []IdentityID
	WindowsMs         []uint64
	MaxBuckets, NowMs uint64
	ThroughMs         *uint64
	IncludeRetired    bool
}

type ConsumptionHistoryPage struct {
	AsOfMs, ThroughMs, ResolutionMs, RetainedFromMs uint64
	Identities                                      []ConsumptionIdentity
}

type ConsumptionIdentity struct {
	ID                              IdentityID
	Found, Reporting, Retired       bool
	Cause                           *ConsumptionCause
	AvailableFromMs, LastSampleAtMs *uint64
	Latest                          *ConsumptionLatest
	Windows                         []ConsumptionWindow
}

type ConsumptionCause string

const (
	ConsumptionNoBinding  ConsumptionCause = "no_binding"
	ConsumptionNoAgent    ConsumptionCause = "no_agent"
	ConsumptionNoSampler  ConsumptionCause = "no_sampler"
	ConsumptionIdle       ConsumptionCause = "idle"
	ConsumptionNotSampled ConsumptionCause = "not_sampled"
)

// RuntimeUsageTarget is stored evidence for one admitted sampler. Callers
// verify the live endpoint and processes before collecting a reading.
type RuntimeUsageTarget struct {
	Binding Binding
	Driver  DriverName
	Mode    ResumeRuntimeMode
	Session string
	State   *ResumeDriverState
	Locator *string
	Fence   string
	Family  *UsageFamilySnapshot // present for a live Codex target
}

// RuntimeUsageObservation is an admitted sample. A nil Reading records a
// sampled no-counter gap. A nil NextState preserves the remembered state.
type RuntimeUsageObservation struct {
	Expected     RuntimeUsageTarget
	NextState    *ResumeDriverState
	Reading      *ConsumptionReading
	Locator      *string
	ObservedAtMs uint64
	Family       *UsageFamilyWrite // nil leaves the family rows alone
}

// UsageFamilySnapshot is the retained family and the other Codex source
// sessions observed together with a live target. A corrupt family is never partial.
type UsageFamilySnapshot struct {
	Stored        *UsageFamily
	Corrupt       bool
	OtherSessions []string
}

type UsageFamily struct {
	Header  UsageFamilyHeader
	Members []UsageFamilyMember
}

type UsageFamilyHeader struct {
	Session string
	Scan    *string
	Edge    []string
	Closed  UsageCounts
	Warm    bool
}

type UsageFamilyMember struct {
	File, Child, Parent string
	Base                UsageCounts
	State               UsageCounterState
	TouchedMs           uint64
}

// UsageFamilyWrite applies a live Codex family update with its sample.
type UsageFamilyWrite struct {
	Reset   bool
	Header  *UsageFamilyHeader
	Deletes []string
	Upserts []UsageFamilyMember
}

type UsageSourceCursor struct {
	Device  uint64       `json:"dev"`
	Inode   uint64       `json:"ino"`
	Offset  uint64       `json:"offset"`
	Last    string       `json:"last,omitempty"`
	Request string       `json:"request,omitempty"`
	Counts  *UsageCounts `json:"counts,omitempty"`
	Discard bool         `json:"discard,omitempty"`
}

type UsageCounts struct {
	Input  uint64 `json:"input"`
	Output uint64 `json:"output"`
	Cached uint64 `json:"cached"`
}

func (c UsageCounts) Tokens() UsageTokens {
	return UsageTokens{InputTokens: c.Input, OutputTokens: c.Output, CachedInputTokens: c.Cached}
}

func (c UsageCounts) Valid() bool {
	return c.Cached <= c.Input && ValidJSSafeInteger(c.Input) && c.Output <= MaxJSSafeInteger-c.Input
}

func (c UsageSourceCursor) Valid() bool {
	if (c.Last == "") != (c.Counts == nil) || c.Last == "" && c.Request != "" {
		return false
	}
	for _, value := range []string{c.Last, c.Request} {
		if value != "" {
			decoded, err := hex.DecodeString(value)
			if err != nil || len(decoded) != 32 {
				return false
			}
		}
	}
	return c.Counts == nil || c.Counts.Valid()
}

type UsageCounterCarry struct {
	Input      uint64 `json:"input"`
	Output     uint64 `json:"output"`
	Cached     uint64 `json:"cached"`
	Incomplete bool   `json:"incomplete,omitempty"`
}

type UsageCounterState struct {
	Value  ConsumptionReading `json:"value"`
	Cursor *UsageSourceCursor `json:"cursor,omitempty"`
	Family *UsageCounterCarry `json:"family,omitempty"`
}

type ConsumptionLatest struct {
	Driver      DriverName         `json:"driver"`
	Session     string             `json:"session"`
	Consumption ConsumptionReading `json:"consumption"`
}

type ConsumptionReading struct {
	UsageTokens
	CacheWriteTokens *uint64          `json:"cacheWriteTokens,omitempty"`
	ModelID          *string          `json:"modelId,omitempty"`
	DeltaByModel     []UsageModel     `json:"deltaByModel,omitzero"`
	RateLimits       *UsageRateLimits `json:"rateLimits,omitempty"`
	Credits          *UsageCredits    `json:"credits,omitempty"`
	ServiceTier      *string          `json:"serviceTier,omitempty"`
	Epoch            string           `json:"epoch"`
	Sequence         uint64           `json:"sequence"`
	ObservedAtMs     uint64           `json:"observedAtMs"`
	Complete         bool             `json:"complete"`
	Gap              bool             `json:"gap"`
	IncompleteReason *string          `json:"incompleteReason,omitempty"`
}

type ConsumptionWindow struct {
	WindowMs, FromMs, ToMs, BucketMs              uint64
	ResolutionMs, AvailableFromMs, RetainedFromMs *uint64
	Buckets                                       []ConsumptionBucket
}

type ConsumptionBucket struct {
	FromMs, ToMs, CoveredMs uint64
	UsageTokens
	Complete, Gap, Discontinuous bool
	CacheWriteTokens             *uint64
	ByModel                      []UsageModel
	ByDriver                     []UsageDriver
	RateLimits                   *UsageRateLimits
	Credits                      *UsageCredits
	ServiceTier                  *string
}

type UsageTokens struct {
	InputTokens       uint64 `json:"inputTokens"`
	OutputTokens      uint64 `json:"outputTokens"`
	CachedInputTokens uint64 `json:"cachedInputTokens"`
}

type UsageModel struct {
	ModelID string `json:"modelId"`
	UsageTokens
	CacheWriteTokens *uint64 `json:"cacheWriteTokens,omitempty"`
}

type UsageDriver struct {
	Driver DriverName `json:"driver"`
	UsageTokens
}

type UsageRateLimits struct {
	Provider     string            `json:"provider"`
	ObservedAtMs uint64            `json:"observedAtMs"`
	Windows      []UsageRateWindow `json:"windows"`
	Account      *UsageRateAccount `json:"account,omitempty"`
}

type UsageRateWindow struct {
	WindowMinutes uint64  `json:"windowMinutes"`
	UsedPercent   float64 `json:"usedPercent"`
	ResetsAtMs    uint64  `json:"resetsAtMs"`
	ObservedAtMs  *uint64 `json:"observedAtMs,omitempty"`
}

type UsageRateAccount struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

type UsageCredits struct {
	ObservedAtMs uint64 `json:"observedAtMs"`
	Balance      string `json:"balance"`
	HasCredits   bool   `json:"hasCredits"`
	Unlimited    bool   `json:"unlimited"`
}

type RetiredRollupQuery struct{ FromMs, NowMs, Limit uint64 }
type RetiredRollupPage struct {
	IdentityIDs []IdentityID
	More        bool
}
type WakeTurnQuery struct {
	IdentityIDs              []IdentityID
	FromMs, ThroughMs, Limit uint64
}
type WakeTurnPage struct {
	FromMs, ThroughMs uint64
	Turns             []WakeTurn
	More              bool
}
type WakeTurn struct {
	IdentityID             IdentityID
	StartedAtMs, EndedAtMs uint64
	RequestIDs             []RequestID
	Measured               bool
	Tokens                 *UsageTokens
	ByModel                []UsageModel
}
