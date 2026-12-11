package digestcmd

import (
	"context"
	"encoding/json"
	"math"
	"math/bits"
	"reflect"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest/pricing"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/digesthistory"
)

type wakeModel struct {
	ID     string
	Tokens pricing.Tokens
}

type wakeTurn struct {
	Identity      string
	EndedAt       uint64
	Measured      bool
	Tokens, Input *uint64
	Models        []wakeModel
}

func parseWakePage(data []byte) ([]wakeTurn, bool, bool) {
	type tokenPair struct {
		Input  *uint64 `json:"inputTokens"`
		Output *uint64 `json:"outputTokens"`
	}
	var page struct {
		Turns []struct {
			Identity *string    `json:"identityId"`
			End      *uint64    `json:"endedAtMs"`
			Measured *bool      `json:"measured"`
			Tokens   *tokenPair `json:"tokens"`
			Models   []struct {
				tokenPair
				ID     *string         `json:"modelId"`
				Cached *uint64         `json:"cachedInputTokens"`
				Write  *uint64         `json:"cacheWriteTokens"`
				Long   json.RawMessage `json:"cacheWrite1hTokens"`
			} `json:"byModel"`
		} `json:"turns"`
		More *bool `json:"more"`
	}
	if json.Unmarshal(data, &page) != nil || page.Turns == nil || page.More == nil {
		return nil, false, false
	}
	turns := make([]wakeTurn, 0, len(page.Turns))
	for _, row := range page.Turns {
		if row.Identity == nil || row.End == nil || row.Measured == nil {
			return nil, false, false
		}
		turn := wakeTurn{Identity: *row.Identity, EndedAt: *row.End, Measured: *row.Measured}
		if pair := row.Tokens; pair != nil {
			if pair.Input == nil || pair.Output == nil {
				return nil, false, false
			}
			total, carry := bits.Add64(*pair.Input, *pair.Output, 0)
			if carry != 0 {
				return nil, false, false
			}
			turn.Input, turn.Tokens = pair.Input, &total
		}
		if row.Models != nil {
			turn.Models = make([]wakeModel, 0, len(row.Models))
		}
		for _, model := range row.Models {
			if model.ID == nil || model.Input == nil || model.Output == nil || model.Cached == nil {
				return nil, false, false
			}
			long, ok := longWrites(model.Long, model.Write)
			if !ok {
				return nil, false, false
			}
			turn.Models = append(turn.Models, wakeModel{*model.ID, pricing.Tokens{
				Input: *model.Input, Cached: *model.Cached, Write: model.Write, Write1h: long, Output: *model.Output,
			}})
		}
		turns = append(turns, turn)
	}
	return turns, *page.More, true
}

func longWrites(raw json.RawMessage, write *uint64) (uint64, bool) {
	if raw == nil {
		return 0, true
	}
	var count *uint64
	if json.Unmarshal(raw, &count) != nil || count == nil {
		return 0, false
	}
	return *count, *count == 0 || (write != nil && *count <= *write)
}

func (c coreClient) wakeTurns(ctx context.Context, from, through uint64) []wakeTurn {
	all := []wakeTurn{}
	cursor := from
	for range 64 {
		data, failure := c.api(ctx, "digest.wakeTurns", map[string]uint64{"fromMs": cursor, "throughMs": through})
		if failure != nil {
			return nil
		}
		page, more, valid := parseWakePage(data)
		if !valid {
			return nil
		}
		for _, turn := range page {
			seen := false
			if turn.EndedAt == cursor {
				for i := len(all) - 1; i >= 0 && all[i].EndedAt == cursor; i-- {
					if reflect.DeepEqual(all[i], turn) {
						seen = true
						break
					}
				}
			}
			if !seen {
				all = append(all, turn)
			}
		}
		if !more || len(page) == 0 {
			return all
		}
		last := page[len(page)-1].EndedAt
		if last <= cursor {
			return nil
		}
		cursor = last
	}
	return nil
}

type arrivalPhases struct {
	Idle                  uint64 `json:"idle"`
	Working               uint64 `json:"working"`
	Waiting               uint64 `json:"waiting"`
	Unknown               uint64 `json:"unknown"`
	deliveries, knownIdle uint64
}

func (a *arrivalPhases) add(items []digesthistory.SettlementInput) {
	known, idle := true, uint64(0)
	for _, item := range items {
		phase := ""
		if item.PhaseAtArrival != nil {
			phase = *item.PhaseAtArrival
		}
		switch phase {
		case "working":
			a.Working++
		case "waiting":
			a.Waiting++
		case "idle":
			a.Idle++
			idle++
		default:
			a.Unknown++
			known = false
		}
	}
	if known {
		a.deliveries++
		a.knownIdle += idle
	}
}

func (a *arrivalPhases) merge(b arrivalPhases) {
	a.Idle += b.Idle
	a.Working += b.Working
	a.Waiting += b.Waiting
	a.Unknown += b.Unknown
	a.deliveries += b.deliveries
	a.knownIdle += b.knownIdle
}

type measuredBasis struct {
	Deliveries uint64 `json:"deliveries"`
	Idle       uint64 `json:"idleArrivals"`
}
type WakeFigures struct {
	MeasuredSaved *int64        `json:"measuredSaved"`
	Basis         measuredBasis `json:"measuredSavedBasis"`
	Arrivals      arrivalPhases `json:"arrivals"`
	WakeUps       *wakeUps      `json:"wakeUps"`
	AvoidedCost   any           `json:"avoidedCost"`
}
type wakeUps struct {
	Delivered int            `json:"delivered"`
	Measured  int            `json:"measured"`
	Partial   int            `json:"partial"`
	Tokens    tokenStatsPair `json:"tokensPerWake"`
	Cost      wakeCost       `json:"costPerWake"`
}
type tokenStatsPair struct {
	Measured *tokenStats `json:"measured"`
	Partial  *tokenStats `json:"partial"`
}
type tokenStats struct {
	Count  int    `json:"count"`
	Mean   uint64 `json:"mean"`
	Median uint64 `json:"median"`
}
type wakeCost struct {
	Median *uint64 `json:"medianUsdMicros"`
	Priced int     `json:"priced"`
	Reason *string `json:"reason"`
	Floor  bool    `json:"lowerBound"`
}
type avoidedKnown struct {
	USD      int64 `json:"usdMicros"`
	Estimate bool  `json:"estimate"`
	Floor    bool  `json:"lowerBound"`
}
type AvoidedUnknown struct {
	USD      *int64 `json:"usdMicros"`
	Reason   string `json:"reason"`
	Estimate bool   `json:"estimate"`
}
type avoidedUnpriced struct {
	AvoidedUnknown
	Models []string `json:"unpricedModels"`
}

func quoteWake(turn wakeTurn, prices *pricing.Table) (uint64, bool, string, []string) {
	if turn.Models == nil || turn.Input == nil {
		return 0, false, "unattributed", nil
	}
	totalInput := uint64(0)
	for _, model := range turn.Models {
		totalInput = saturatedAdd(totalInput, model.Tokens.Input)
	}
	if totalInput != *turn.Input {
		return 0, false, "unattributed", nil
	}
	var reason string
	var unpriced []string
	total, floor := uint64(0), false
	for _, model := range turn.Models {
		quote, why := prices.Quote(model.ID, turn.EndedAt, model.Tokens)
		if why != "" {
			if reason == "" {
				reason = string(why)
			}
			unpriced = append(unpriced, model.ID)
		} else {
			total = saturatedAdd(total, quote.USDMicros)
			floor = floor || quote.LowerBound
		}
	}
	return total, floor, reason, unpriced
}

func saturatedAdd(a, b uint64) uint64 {
	sum, carry := bits.Add64(a, b, 0)
	if carry != 0 {
		return math.MaxUint64
	}
	return sum
}

func tokenMetric(values []uint64) *tokenStats {
	if len(values) == 0 {
		return nil
	}
	count := uint64(len(values))
	high, low := uint64(0), count/2
	for _, value := range values {
		var carry uint64
		low, carry = bits.Add64(low, value, 0)
		high += carry
	}
	mean, _ := bits.Div64(high, low, count)
	slices.Sort(values)
	return &tokenStats{len(values), mean, values[(len(values)-1)/2]}
}

func measuredWakeFigures(turns []wakeTurn, arrivals arrivalPhases, prices *pricing.Table) WakeFigures {
	result := WakeFigures{Basis: measuredBasis{arrivals.deliveries, arrivals.knownIdle}, Arrivals: arrivals}
	if arrivals.deliveries > 0 {
		value := int64(arrivals.knownIdle) - int64(arrivals.deliveries)
		result.MeasuredSaved = &value
	}
	if turns == nil {
		result.AvoidedCost = AvoidedUnknown{nil, "wake_turns_unavailable", true}
		return result
	}
	var measured, partial, costs []uint64
	lower := false
	reason := "no_measured_turn"
	models := []string{}
	for _, turn := range turns {
		if turn.Tokens == nil {
			continue
		}
		if !turn.Measured {
			partial = append(partial, *turn.Tokens)
			continue
		}
		measured = append(measured, *turn.Tokens)
		cost, floor, why, unpriced := quoteWake(turn, prices)
		if why == "" {
			costs = append(costs, cost)
			lower = lower || floor
		} else {
			if reason != "no_price" {
				reason = why
			}
			models = append(models, unpriced...)
			if why == "unattributed" {
				for _, model := range turn.Models {
					if _, unpricedReason := prices.Quote(model.ID, turn.EndedAt, model.Tokens); unpricedReason != "" {
						models = append(models, model.ID)
					}
				}
			}
		}
	}
	var median *uint64
	var costReason *string
	if len(costs) > 0 {
		slices.Sort(costs)
		median = &costs[(len(costs)-1)/2]
	} else {
		costReason = &reason
	}
	result.WakeUps = &wakeUps{len(turns), len(measured), len(partial), tokenStatsPair{tokenMetric(measured), tokenMetric(partial)},
		wakeCost{median, len(costs), costReason, median != nil && lower}}
	switch {
	case result.MeasuredSaved == nil:
		result.AvoidedCost = AvoidedUnknown{nil, "no_known_arrivals", true}
	case median != nil && len(costs) == len(measured):
		result.AvoidedCost = avoidedKnown{scaledCost(*result.MeasuredSaved, *median), true, lower}
	default:
		slices.Sort(models)
		result.AvoidedCost = avoidedUnpriced{AvoidedUnknown{nil, reason, true}, slices.Compact(models)}
	}
	return result
}

func scaledCost(saved int64, cost uint64) int64 {
	price := int64(min(cost, math.MaxInt64))
	if price != 0 {
		if saved > math.MaxInt64/price {
			return math.MaxInt64
		}
		if saved < math.MinInt64/price {
			return math.MinInt64
		}
	}
	return saved * price
}

type wakePricingDocument struct {
	Version     string  `json:"version"`
	AsOf        string  `json:"asOf"`
	Basis       string  `json:"basis"`
	Origin      string  `json:"origin"`
	FetchedAtMs *uint64 `json:"fetchedAtMs"`
}

type wakeMethodDocument struct {
	MeasuredTurn  string              `json:"measuredTurn"`
	Tokens        string              `json:"tokens"`
	Cost          string              `json:"cost"`
	Pricing       wakePricingDocument `json:"pricing"`
	MeasuredSaved string              `json:"measuredSaved"`
	TurnsSaved    string              `json:"turnsSaved"`
	AvoidedCost   string              `json:"avoidedCost"`
	Limits        []string            `json:"limits"`
}

func reportWakeMethod(prices pricing.Resolved) wakeMethodDocument {
	price := prices.Document()
	return wakeMethodDocument{
		MeasuredTurn:  "Core's sum of the member's own 5-second usage buckets over the first turn after a hand-over; measured only when both turn boundaries carried a usage read and continuous complete reads cover the span between them, otherwise counted as partial",
		Tokens:        "input plus output tokens; reasoning tokens are not in the usage record and are not counted",
		Cost:          "API-equivalent: each model's uncached input, cached input, cache writes and output at its listed rates; a model without a price row stays unpriced (no_price), a class with tokens and no rate stays unpriced (class_price_missing), and a share no model claims stays unpriced (unattributed); cache writes the turn did not report are priced at the input rate where the provider bills them separately, which makes the figure a floor (lowerBound)",
		Pricing:       wakePricingDocument{price.Version, price.AsOf, price.Basis, price.Origin, price.FetchedAtMs},
		MeasuredSaved: "held messages that arrived while their member was idle, less the deliveries of those checklists; counted only for checklists whose every message has a known arrival phase; messages that arrived while it was working or waiting would have joined that turn",
		TurnsSaved:    "upper bound: every held message counted as its own wake-up",
		AvoidedCost:   "estimate: measuredSaved times the member's median measured cost per wake-up, only when every measured wake-up had a price; the total is the sum over those members, with the members it covers and those without a price listed",
		Limits: []string{
			"A 5-second bucket cannot be split: the start bucket's earlier tokens are taken out, so a turn shorter than its reads may read as partial.",
			"Members whose driver reports no activity have unknown arrival phases and no measuredSaved.",
			"History before wake-up measurement has no measured turns.",
		},
	}
}
