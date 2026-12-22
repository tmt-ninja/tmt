package digestcmd

import (
	"encoding/json"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest/pricing"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

type UsageTokens struct {
	Input  uint64 `json:"input"`
	Output uint64 `json:"output"`
	Cached uint64 `json:"cached"`
}

func (tokens UsageTokens) add(other UsageTokens) (UsageTokens, bool) {
	sum := UsageTokens{tokens.Input + other.Input, tokens.Output + other.Output, tokens.Cached + other.Cached}
	return sum, core.ValidJSSafeInteger(sum.Input) && core.ValidJSSafeInteger(sum.Output) && core.ValidJSSafeInteger(sum.Cached)
}

func (tokens UsageTokens) subtract(other UsageTokens) (UsageTokens, bool) {
	if tokens.Input < other.Input || tokens.Output < other.Output || tokens.Cached < other.Cached {
		return UsageTokens{}, false
	}
	return UsageTokens{tokens.Input - other.Input, tokens.Output - other.Output, tokens.Cached - other.Cached}, true
}

type UsageWireTokens struct {
	Input  *uint64 `json:"inputTokens"`
	Output *uint64 `json:"outputTokens"`
	Cached *uint64 `json:"cachedInputTokens"`
}

func (wire UsageWireTokens) tokens() (UsageTokens, bool) {
	if !safeUsageNumbers(wire.Input, wire.Output, wire.Cached) {
		return UsageTokens{}, false
	}
	return UsageTokens{*wire.Input, *wire.Output, *wire.Cached}, true
}

func safeUsageNumbers(wire ...*uint64) bool {
	for _, count := range wire {
		if count == nil || !core.ValidJSSafeInteger(*count) {
			return false
		}
	}
	return true
}

type usageWindow struct {
	From uint64 `json:"fromMs"`
	To   uint64 `json:"toMs"`
}

type usageModel struct {
	ID     string
	Tokens UsageTokens
	Write  *uint64
	Hour   uint64
}

func (model usageModel) quote(table *pricing.Table, at uint64) (pricing.Quote, pricing.PriceExplanation, pricing.Reason) {
	return table.QuoteWithExplanation(model.ID, at, pricing.Tokens{Input: model.Tokens.Input, Cached: model.Tokens.Cached,
		Write: model.Write, Write1h: model.Hour, Output: model.Tokens.Output})
}

type usageDriver struct {
	ID     string
	Tokens UsageTokens
}

type usagePoint struct {
	UsageTokens
	From     uint64  `json:"fromMs"`
	To       uint64  `json:"toMs"`
	Covered  uint64  `json:"coveredMs"`
	Complete bool    `json:"complete"`
	Tier     *string `json:"serviceTier,omitempty"`
	credit   *usageCredit
}

type usageCredit struct {
	Balance    string
	At         uint64
	HasCredits bool
	Unlimited  bool
}

type usageCoverage struct {
	Covered          uint64 `json:"coveredMs"`
	Window           uint64 `json:"windowMs"`
	Starts           uint64 `json:"startsAtMs"`
	Complete         bool   `json:"complete"`
	Gap              bool   `json:"gap"`
	IncompleteReason string `json:"incompleteReason,omitempty"`
}

type usageSeat struct {
	Label     UsageLabel
	Totals    UsageTokens
	Models    []usageModel
	Drivers   []usageDriver
	Remainder UsageTokens
	Series    []usagePoint
	Coverage  usageCoverage
	Limits    *usageLimitObservation
}

type usageUnavailable struct {
	UsageLabel
	Reason string `json:"reason"`
	Cause  string `json:"cause,omitempty"`
}

type usageHistory struct {
	Window      *usageWindow
	Seats       []usageSeat
	Unavailable []usageUnavailable
}

type usageBucketWire struct {
	UsageWireTokens
	Covered  *uint64         `json:"coveredMs"`
	From     *uint64         `json:"fromMs"`
	To       *uint64         `json:"toMs"`
	Complete bool            `json:"complete"`
	Gap      bool            `json:"gap"`
	Tier     *string         `json:"serviceTier"`
	Credits  json.RawMessage `json:"credits"`
	Limits   json.RawMessage `json:"rateLimits"`
	Models   json.RawMessage `json:"byModel"`
	Drivers  json.RawMessage `json:"byDriver"`
}

type usageWindowWire struct {
	Available *uint64           `json:"availableFromMs"`
	Retained  *uint64           `json:"retainedFromMs"`
	Length    *uint64           `json:"windowMs"`
	From      *uint64           `json:"fromMs"`
	To        *uint64           `json:"toMs"`
	Buckets   []usageBucketWire `json:"buckets"`
}

type usageHistoryWire struct {
	Identities []struct {
		ID      string            `json:"id"`
		Found   bool              `json:"found"`
		Cause   string            `json:"cause"`
		Windows []usageWindowWire `json:"windows"`
		Latest  struct {
			Consumption struct {
				IncompleteReason string          `json:"incompleteReason"`
				Limits           json.RawMessage `json:"rateLimits"`
			} `json:"consumption"`
		} `json:"latest"`
	} `json:"identities"`
}

func readUsageHistory(data []byte, ids []string) (*usageHistoryWire, *operationError) {
	var document usageHistoryWire
	if json.Unmarshal(data, &document) != nil || document.Identities == nil || len(document.Identities) != len(ids) {
		return nil, invalidUsage("consumption history")
	}
	for i, id := range ids {
		if document.Identities[i].ID != id {
			return nil, invalidUsage("consumption history")
		}
	}
	return &document, nil
}

func joinUsageHistory(total, series *usageHistoryWire, labels map[string]UsageLabel) (usageHistory, *operationError) {
	var result usageHistory
	for i, row := range total.Identities {
		label := labels[row.ID]
		if !row.Found {
			result.Unavailable = append(result.Unavailable, usageUnavailable{UsageLabel: label, Reason: "not_found"})
			continue
		}
		if len(row.Windows) == 0 {
			return usageHistory{}, invalidUsage("consumption history")
		}
		totalWindow := row.Windows[0]
		if !safeUsageNumbers(totalWindow.From, totalWindow.To) {
			return usageHistory{}, invalidUsage("consumption window")
		}
		if result.Window == nil {
			result.Window = &usageWindow{*totalWindow.From, *totalWindow.To}
		}
		if totalWindow.Available == nil {
			cause := row.Cause
			if !usageName(cause, 24, "_", false) {
				cause = ""
			}
			result.Unavailable = append(result.Unavailable, usageUnavailable{label, "no_evidence", cause})
			continue
		}
		if !safeUsageNumbers(totalWindow.Available) {
			return usageHistory{}, invalidUsage("consumption window")
		}
		if len(totalWindow.Buckets) != 1 {
			return usageHistory{}, invalidUsage("consumption history")
		}
		bucket := totalWindow.Buckets[0]
		tokens, valid := bucket.tokens()
		if !valid || !safeUsageNumbers(bucket.Covered) {
			return usageHistory{}, invalidUsage("consumption bucket")
		}
		line := series.Identities[i]
		if len(line.Windows) == 0 || line.Windows[0].Buckets == nil {
			return usageHistory{}, invalidUsage("consumption series")
		}
		points, limits, failure := usageSeries(line.Windows[0].Buckets, row.Latest.Consumption.Limits)
		if failure != nil {
			return usageHistory{}, failure
		}
		models, remainder, failure := usageModels(bucket.Models, tokens)
		if failure != nil {
			return usageHistory{}, failure
		}
		drivers, failure := usageDrivers(bucket.Drivers, tokens)
		if failure != nil {
			return usageHistory{}, failure
		}
		reason := row.Latest.Consumption.IncompleteReason
		if len(reason) > 32 || strings.IndexFunc(reason, func(ch rune) bool { return !(ch >= 'a' && ch <= 'z') && ch != '-' }) >= 0 {
			reason = ""
		}
		result.Seats = append(result.Seats, usageSeat{Label: label, Totals: tokens, Models: models, Remainder: remainder,
			Drivers: drivers, Series: points, Limits: limits, Coverage: usageCoverage{
				*bucket.Covered, subtract(*totalWindow.To, *totalWindow.From), max(*totalWindow.Available, *totalWindow.From),
				bucket.Complete, bucket.Gap, reason,
			}})
	}
	return result, nil
}

func usageModels(raw []byte, totals UsageTokens) ([]usageModel, UsageTokens, *operationError) {
	if raw == nil {
		return nil, totals, nil
	}
	var rows []struct {
		UsageWireTokens
		Model *string         `json:"modelId"`
		Write *uint64         `json:"cacheWriteTokens"`
		Hour  json.RawMessage `json:"cacheWrite1hTokens"`
	}
	invalid := invalidUsage("consumption attribution")
	if json.Unmarshal(raw, &rows) != nil || rows == nil {
		return nil, UsageTokens{}, invalid
	}
	var models []usageModel
	for _, row := range rows {
		tokens, valid := row.tokens()
		hour, validHour := longWrites(row.Hour, row.Write)
		if !valid || !validHour || row.Model == nil ||
			(row.Write != nil && (!core.ValidJSSafeInteger(*row.Write) || *row.Write+tokens.Cached > tokens.Input)) {
			return nil, UsageTokens{}, invalid
		}
		totals, valid = totals.subtract(tokens)
		if !valid {
			return nil, UsageTokens{}, invalid
		}
		models = append(models, usageModel{*row.Model, tokens, row.Write, hour})
	}
	return models, totals, nil
}

func usageDrivers(raw []byte, totals UsageTokens) ([]usageDriver, *operationError) {
	if raw == nil {
		return nil, nil
	}
	var rows []struct {
		UsageWireTokens
		ID string `json:"driver"`
	}
	invalid := invalidUsage("driver attribution")
	if json.Unmarshal(raw, &rows) != nil || rows == nil || len(rows) > 4 {
		return nil, invalid
	}
	drivers := make([]usageDriver, 0, len(rows))
	for _, row := range rows {
		tokens, valid := row.tokens()
		if !valid || tokens.Cached > tokens.Input || !core.ValidJSSafeInteger(tokens.Input+tokens.Output) ||
			!usageName(row.ID, 64, "-_", true) || (len(drivers) > 0 && drivers[len(drivers)-1].ID >= row.ID) {
			return nil, invalid
		}
		totals, valid = totals.subtract(tokens)
		if !valid {
			return nil, invalid
		}
		drivers = append(drivers, usageDriver{row.ID, tokens})
	}
	return drivers, nil
}

func usageSeries(buckets []usageBucketWire, latest json.RawMessage) ([]usagePoint, *usageLimitObservation, *operationError) {
	limits := parseUsageLimits(latest)
	points := make([]usagePoint, 0, len(buckets))
	for _, bucket := range buckets {
		tokens, valid := bucket.tokens()
		credit, validCredit := parseUsageCredit(bucket.Credits)
		if !valid || !validCredit || !safeUsageNumbers(bucket.From, bucket.To, bucket.Covered) ||
			(bucket.Tier != nil && !usageName(*bucket.Tier, 24, "_", false)) {
			return nil, nil, invalidUsage("consumption series")
		}
		points = append(points, usagePoint{tokens, *bucket.From, *bucket.To, *bucket.Covered, bucket.Complete, bucket.Tier, credit})
		if found := parseUsageLimits(bucket.Limits); found != nil && (limits == nil || found.At > limits.At) {
			limits = found
		}
	}
	return points, limits, nil
}

func parseUsageCredit(raw json.RawMessage) (*usageCredit, bool) {
	if raw == nil || string(raw) == "null" {
		return nil, true
	}
	var row struct {
		Balance   string  `json:"balance"`
		At        *uint64 `json:"observedAtMs"`
		Credits   *bool   `json:"hasCredits"`
		Unlimited *bool   `json:"unlimited"`
	}
	if json.Unmarshal(raw, &row) != nil || !safeUsageNumbers(row.At) || *row.At == 0 ||
		row.Credits == nil || row.Unlimited == nil || row.Balance == "" || len(row.Balance) > 28 ||
		strings.IndexFunc(row.Balance, func(ch rune) bool { return (ch < '0' || ch > '9') && ch != '.' }) >= 0 ||
		strings.Count(row.Balance, ".") > 1 || strings.HasPrefix(row.Balance, ".") || strings.HasSuffix(row.Balance, ".") {
		return nil, false
	}
	return &usageCredit{row.Balance, *row.At, *row.Credits, *row.Unlimited}, true
}

func usageName(name string, limit int, punctuation string, digits bool) bool {
	return len(name) > 0 && len(name) <= limit && name[0] >= 'a' && name[0] <= 'z' &&
		strings.IndexFunc(name, func(ch rune) bool {
			return !(ch >= 'a' && ch <= 'z') && !(digits && ch >= '0' && ch <= '9') && !strings.ContainsRune(punctuation, ch)
		}) == -1
}
