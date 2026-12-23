package api

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const (
	fineBucketMs       = 5_000
	rollupBucketMs     = 300_000
	fineMaxWindowMs    = 3_600_000
	maxResponseBuckets = 23_040
)

type usageAction func(context.Context, ports.UsageStore) (any, error)

func decodeUsage(operation string, input jsontext.Value, now uint64) usageAction {
	switch operation {
	case "consumption.history":
		query, ok := decodeConsumptionHistory(input, now)
		if !ok {
			return nil
		}
		return func(ctx context.Context, store ports.UsageStore) (any, error) {
			page, err := store.ConsumptionHistory(ctx, query)
			return consumptionDocument(page), err
		}
	case "consumption.retired":
		var wire struct {
			FromMs *uint64 `json:"fromMs"`
		}
		if !decodeObject(input, &wire) || wire.FromMs == nil || !core.ValidJSSafeInteger(*wire.FromMs) || *wire.FromMs > now {
			return nil
		}
		return func(ctx context.Context, store ports.UsageStore) (any, error) {
			page, err := store.RetiredWithRollup(ctx, core.RetiredRollupQuery{FromMs: *wire.FromMs, NowMs: now, Limit: 256})
			return map[string]any{"fromMs": *wire.FromMs, "identityIds": page.IdentityIDs, "truncated": page.More}, err
		}
	case "digest.wakeTurns":
		wire := struct {
			IdentityIDs jsontext.Value `json:"identityIds"`
			FromMs      *uint64        `json:"fromMs"`
			ThroughMs   *uint64        `json:"throughMs"`
			Limit       uint64         `json:"limit"`
		}{Limit: 1000}
		if !decodeObject(input, &wire) ||
			wire.FromMs == nil || wire.ThroughMs == nil || *wire.FromMs > *wire.ThroughMs ||
			!core.ValidJSSafeInteger(*wire.ThroughMs) || wire.Limit < 1 || wire.Limit > 1000 {
			return nil
		}
		var identities []core.IdentityID
		if wire.IdentityIDs != nil && (wire.IdentityIDs.Kind() != '[' ||
			json.Unmarshal(wire.IdentityIDs, &identities) != nil || !validIdentities(identities, 0, 256)) {
			return nil
		}
		query := core.WakeTurnQuery{IdentityIDs: identities, FromMs: *wire.FromMs, ThroughMs: *wire.ThroughMs, Limit: wire.Limit}
		return func(ctx context.Context, store ports.UsageStore) (any, error) {
			page, err := store.WakeTurns(ctx, query)
			return wakeTurnsDocument(page), err
		}
	default:
		return nil
	}
}

func decodeConsumptionHistory(input jsontext.Value, now uint64) (core.ConsumptionHistoryQuery, bool) {
	wire := struct {
		IdentityIDs    []core.IdentityID `json:"identityIds"`
		WindowsMs      []uint64          `json:"windowsMs"`
		MaxBuckets     uint64            `json:"maxBuckets"`
		IncludeRetired jsontext.Value    `json:"includeRetired"`
		ThroughMs      jsontext.Value    `json:"throughMs"`
	}{MaxBuckets: 120}
	if !decodeObject(input, &wire) || !validIdentities(wire.IdentityIDs, 1, 32) || !distinct(wire.IdentityIDs) ||
		len(wire.WindowsMs) < 1 || !validUsageWindowBudget(wire.WindowsMs, wire.MaxBuckets, len(wire.IdentityIDs)) {
		return core.ConsumptionHistoryQuery{}, false
	}

	query := core.ConsumptionHistoryQuery{IdentityIDs: wire.IdentityIDs, WindowsMs: wire.WindowsMs, MaxBuckets: wire.MaxBuckets, NowMs: now}
	if wire.IncludeRetired != nil {
		if wire.IncludeRetired.Kind() == 'n' || json.Unmarshal(wire.IncludeRetired, &query.IncludeRetired) != nil {
			return core.ConsumptionHistoryQuery{}, false
		}
	}
	if wire.ThroughMs != nil {
		var cut uint64
		if wire.ThroughMs.Kind() != '0' || json.Unmarshal(wire.ThroughMs, &cut) != nil ||
			cut%fineBucketMs != 0 || cut > now || now-cut > 60_000 {
			return core.ConsumptionHistoryQuery{}, false
		}
		query.ThroughMs = &cut
	}

	return query, true
}

func validUsageWindowBudget(windows []uint64, maxBuckets uint64, identities int) bool {
	if len(windows) > 3 || !distinct(windows) || maxBuckets < 1 || maxBuckets > 720 {
		return false
	}
	var buckets uint64
	for _, window := range windows {
		resolution := uint64(fineBucketMs)
		if window > fineMaxWindowMs {
			resolution = rollupBucketMs
		}
		if window == 0 || window > 32*core.RetentionDayMs || window%resolution != 0 {
			return false
		}
		buckets += min(window/resolution, maxBuckets)
	}
	return buckets*uint64(identities) <= maxResponseBuckets
}

func distinct[T comparable](items []T) bool {
	seen := make(map[T]struct{}, len(items))
	for _, item := range items {
		if _, exists := seen[item]; exists {
			return false
		}
		seen[item] = struct{}{}
	}
	return true
}

func consumptionDocument(page core.ConsumptionHistoryPage) any {
	identities := make([]any, 0, len(page.Identities))
	for _, identity := range page.Identities {
		identities = append(identities, consumptionIdentityDocument(identity))
	}
	// Native consumption_history.rs page json! order.
	return struct {
		AsOfMs         any   `json:"asOfMs"`
		ThroughMs      any   `json:"throughMs"`
		RetainedFromMs any   `json:"retainedFromMs"`
		ResolutionMs   any   `json:"resolutionMs"`
		Identities     []any `json:"identities"`
	}{page.AsOfMs, page.ThroughMs, page.RetainedFromMs, page.ResolutionMs, identities}
}

// consumptionIdentity follows native storage/consumption_history.rs: id, found,
// reporting, availableFromMs, lastSampleAtMs, latest, windows, then cause and
// retired as appended. These documents are plain structs: a history answer has
// up to 11,520 buckets, and nested marshalers would check each one again at
// every level.
type consumptionIdentity struct {
	ID              core.IdentityID         `json:"id"`
	Found           bool                    `json:"found"`
	Reporting       bool                    `json:"reporting"`
	AvailableFromMs *uint64                 `json:"availableFromMs"`
	LastSampleAtMs  *uint64                 `json:"lastSampleAtMs"`
	Latest          *core.ConsumptionLatest `json:"latest"`
	Windows         []any                   `json:"windows"`
	Cause           *core.ConsumptionCause  `json:"cause,omitzero"`
	Retired         bool                    `json:"retired,omitzero"`
}

func consumptionIdentityDocument(identity core.ConsumptionIdentity) any {
	if !identity.Found {
		return struct {
			ID    core.IdentityID `json:"id"`
			Found bool            `json:"found"`
		}{identity.ID, false}
	}
	row := consumptionIdentity{
		ID: identity.ID, Found: true, Reporting: identity.Reporting, AvailableFromMs: identity.AvailableFromMs,
		LastSampleAtMs: identity.LastSampleAtMs, Latest: identity.Latest,
		Windows: make([]any, 0, len(identity.Windows)), Retired: identity.Retired,
	}
	if !identity.Reporting {
		row.Cause = identity.Cause
	}
	for _, window := range identity.Windows {
		row.Windows = append(row.Windows, consumptionWindowDocument(window))
	}
	return row
}

// consumptionWindow follows native consumption_history.rs project. A rollup
// window appends resolutionMs, availableFromMs and retainedFromMs.
type consumptionWindow struct {
	WindowMs uint64              `json:"windowMs"`
	FromMs   uint64              `json:"fromMs"`
	ToMs     uint64              `json:"toMs"`
	BucketMs uint64              `json:"bucketMs"`
	Buckets  []consumptionBucket `json:"buckets"`
}

// consumptionBucket is the bucket json! order, then the Details fields,
// rateLimits, credits and serviceTier.
type consumptionBucket struct {
	FromMs            uint64                `json:"fromMs"`
	ToMs              uint64                `json:"toMs"`
	InputTokens       uint64                `json:"inputTokens"`
	OutputTokens      uint64                `json:"outputTokens"`
	CachedInputTokens uint64                `json:"cachedInputTokens"`
	CoveredMs         uint64                `json:"coveredMs"`
	Complete          bool                  `json:"complete"`
	Gap               bool                  `json:"gap"`
	Discontinuous     bool                  `json:"discontinuous"`
	CacheWriteTokens  *uint64               `json:"cacheWriteTokens,omitzero"`
	ByModel           []core.UsageModel     `json:"byModel,omitempty"`
	ByDriver          []core.UsageDriver    `json:"byDriver,omitzero"`
	RateLimits        *core.UsageRateLimits `json:"rateLimits,omitzero"`
	Credits           *core.UsageCredits    `json:"credits,omitzero"`
	ServiceTier       *string               `json:"serviceTier,omitzero"`
}

func consumptionWindowDocument(window core.ConsumptionWindow) any {
	document := consumptionWindow{WindowMs: window.WindowMs, FromMs: window.FromMs, ToMs: window.ToMs,
		BucketMs: window.BucketMs, Buckets: make([]consumptionBucket, 0, len(window.Buckets))}
	for _, bucket := range window.Buckets {
		document.Buckets = append(document.Buckets, consumptionBucket{
			FromMs: bucket.FromMs, ToMs: bucket.ToMs, InputTokens: bucket.InputTokens,
			OutputTokens: bucket.OutputTokens, CachedInputTokens: bucket.CachedInputTokens,
			CoveredMs: bucket.CoveredMs, Complete: bucket.Complete, Gap: bucket.Gap, Discontinuous: bucket.Discontinuous,
			CacheWriteTokens: bucket.CacheWriteTokens, ByModel: bucket.ByModel, ByDriver: bucket.ByDriver,
			RateLimits: bucket.RateLimits, Credits: bucket.Credits, ServiceTier: bucket.ServiceTier,
		})
	}
	if window.ResolutionMs == nil {
		return document
	}
	return struct {
		consumptionWindow
		ResolutionMs    uint64  `json:"resolutionMs"`
		AvailableFromMs *uint64 `json:"availableFromMs"`
		RetainedFromMs  *uint64 `json:"retainedFromMs"`
	}{document, *window.ResolutionMs, window.AvailableFromMs, window.RetainedFromMs}
}

// wakeTurnsPage and wakeTurnRow keep native wake_turns.rs json! order.
type wakeTurnsPage struct {
	FromMs    uint64        `json:"fromMs"`
	ThroughMs uint64        `json:"throughMs"`
	Turns     []wakeTurnRow `json:"turns"`
	More      bool          `json:"more"`
}

type wakeTurnRow struct {
	IdentityID  core.IdentityID    `json:"identityId"`
	StartedAtMs uint64             `json:"startedAtMs"`
	EndedAtMs   uint64             `json:"endedAtMs"`
	RequestIDs  []core.RequestID   `json:"requestIds"`
	Measured    bool               `json:"measured"`
	Tokens      *core.UsageTokens  `json:"tokens"`
	ByModel     *[]core.UsageModel `json:"byModel"`
}

func wakeTurnsDocument(page core.WakeTurnPage) wakeTurnsPage {
	turns := make([]wakeTurnRow, 0, len(page.Turns))
	for _, turn := range page.Turns {
		requests := turn.RequestIDs
		if requests == nil {
			requests = []core.RequestID{}
		}
		// A turn without a model split answers null, as native's Option does.
		var models *[]core.UsageModel
		if turn.ByModel != nil {
			models = &turn.ByModel
		}
		turns = append(turns, wakeTurnRow{
			IdentityID: turn.IdentityID, StartedAtMs: turn.StartedAtMs, EndedAtMs: turn.EndedAtMs,
			RequestIDs: requests, Measured: turn.Measured, Tokens: turn.Tokens, ByModel: models,
		})
	}
	return wakeTurnsPage{FromMs: page.FromMs, ThroughMs: page.ThroughMs, Turns: turns, More: page.More}
}
