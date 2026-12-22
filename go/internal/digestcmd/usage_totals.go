package digestcmd

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest/pricing"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

const usageUnattributed = "unattributed"

type usageListCost struct {
	Micros uint64 `json:"usdMicros"`
	Floor  bool   `json:"lowerBound"`
}

type UsageCosts struct {
	Cost        *usageListCost `json:"cost"`
	Unavailable []string       `json:"costUnavailable"`
}

type usageCostTally struct {
	micros  uint64
	floor   bool
	reasons map[string]bool
}

func (t *usageCostTally) refuse(reason string) {
	if t.reasons == nil {
		t.reasons = make(map[string]bool)
	}
	t.reasons[reason] = true
}

func (t *usageCostTally) add(micros uint64) {
	if sum := t.micros + micros; core.ValidJSSafeInteger(sum) {
		t.micros = sum
	} else {
		t.refuse("unsafe_cost")
	}
}

func (t *usageCostTally) merge(other usageCostTally) {
	t.add(other.micros)
	t.floor = t.floor || other.floor
	for reason := range other.reasons {
		t.refuse(reason)
	}
}

func (t usageCostTally) reasonsList() []string {
	return append([]string{}, slices.Sorted(maps.Keys(t.reasons))...)
}

func (t usageCostTally) document() UsageCosts {
	result := UsageCosts{Unavailable: t.reasonsList()}
	if len(t.reasons) == 0 {
		result.Cost = &usageListCost{t.micros, t.floor}
	}
	return result
}

type usageByModel struct {
	UsageTokens
	Write *uint64 `json:"cacheWrite"`
	ID    string  `json:"modelId"`
	UsageCosts
}

type usageSeatReport struct {
	UsageLabel
	Totals   UsageTokens    `json:"totals"`
	Lines    []string       `json:"lines"`
	ByModel  []usageByModel `json:"byModel"`
	Series   []usagePoint   `json:"series"`
	Coverage usageCoverage  `json:"coverage"`
	UsageCosts
	Unattributed *UsageTokens `json:"unattributed,omitempty"`
}

type usagePriceExplanation struct {
	TableVersion string            `json:"tableVersion"`
	Row          *pricing.PriceRow `json:"row,omitempty"`
	Missing      string            `json:"missing,omitempty"`
}

type usageModelReport struct {
	ID     string `json:"modelId"`
	Line   string `json:"line"`
	Totals struct {
		UsageTokens
		Write *uint64 `json:"cacheWrite"`
	} `json:"totals"`
	Seats   []string `json:"seats"`
	Partial int      `json:"partialSeats"`
	UsageCosts
	PriceExplanation *usagePriceExplanation `json:"priceExplanation,omitempty"`
}

type usageLineReport struct {
	Line    string      `json:"line"`
	Totals  UsageTokens `json:"totals"`
	Seats   int         `json:"seats"`
	Partial int         `json:"partialSeats"`
	UsageCosts
}

type usageProviderCost struct {
	Micros uint64 `json:"usdMicros"`
}

type usageProviderReport struct {
	Driver      string             `json:"driver"`
	Totals      UsageTokens        `json:"totals"`
	Seats       []string           `json:"seats"`
	Partial     int                `json:"partialSeats"`
	Cost        *usageProviderCost `json:"inputCost"`
	Unavailable []string           `json:"costUnavailable"`
}

type usageOtherSessions struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

type usageSection struct {
	Seats                []usageSeatReport     `json:"seats"`
	Unavailable          []usageUnavailable    `json:"unavailable"`
	Other                usageOtherSessions    `json:"otherSessions"`
	Models               []usageModelReport    `json:"models"`
	Lines                []usageLineReport     `json:"lines"`
	Providers            []usageProviderReport `json:"providers"`
	ProviderUnattributed UsageTokens           `json:"providerUnattributed"`
}

type usageGroup struct {
	tokens      UsageTokens
	seats       map[string]bool
	cost        usageCostTally
	cacheWrites *uint64
	priceRow    *pricing.PriceRow
}

func addUsageGroup(groups map[string]*usageGroup, key string, seat usageSeat, tokens UsageTokens) (*usageGroup, bool) {
	group := groups[key]
	if group == nil {
		zero := uint64(0)
		group = &usageGroup{seats: map[string]bool{}, cacheWrites: &zero}
		groups[key] = group
	}
	var ok bool
	group.tokens, ok = group.tokens.add(tokens)
	group.seats[seat.Label.ID] = !seat.Coverage.Complete
	return group, ok
}

func partialUsageSeats(seats map[string]bool) int {
	count := 0
	for _, partial := range seats {
		if partial {
			count++
		}
	}
	return count
}

func usageLine(model string) string {
	switch {
	case strings.HasPrefix(model, "claude-"):
		return "claude"
	case strings.HasPrefix(model, "gpt-"):
		return "gpt"
	default:
		return "other"
	}
}

func assembleUsage(history usageHistory, table *pricing.Table, now uint64, explainPrice bool) (usageSection, map[string]*usageGroup, *operationError) {
	sections := usageSection{Seats: make([]usageSeatReport, 0, len(history.Seats)), Unavailable: append([]usageUnavailable{}, history.Unavailable...),
		Other: usageOtherSessions{"other sessions", "no_source"}, Models: []usageModelReport{}, Lines: []usageLineReport{}, Providers: []usageProviderReport{}}
	models, lines, drivers := map[string]*usageGroup{}, map[string]*usageGroup{}, map[string]*usageGroup{}
	for _, seat := range history.Seats {
		report, failure := assembleUsageSeat(seat, models, lines, table, now)
		if failure != nil {
			return usageSection{}, nil, failure
		}
		sections.Seats = append(sections.Seats, report)
		remainder, failure := groupUsageProviders(seat, drivers, table, now)
		if failure != nil {
			return usageSection{}, nil, failure
		}
		var valid bool
		sections.ProviderUnattributed, valid = sections.ProviderUnattributed.add(remainder)
		if !valid {
			return usageSection{}, nil, invalidUsage("provider total")
		}
	}
	for _, key := range slices.Sorted(maps.Keys(models)) {
		group := models[key]
		line := usageLine(key)
		lines[line].cost.merge(group.cost)
		row := usageModelReport{ID: key, Line: line, Seats: slices.Sorted(maps.Keys(group.seats)),
			Partial: partialUsageSeats(group.seats), UsageCosts: group.cost.document()}
		row.Totals.UsageTokens, row.Totals.Write = group.tokens, group.cacheWrites
		if explainPrice {
			row.PriceExplanation = buildPriceExplanation(group, table.Version())
		}
		sections.Models = append(sections.Models, row)
	}
	for _, key := range slices.Sorted(maps.Keys(lines)) {
		group := lines[key]
		if key == usageUnattributed {
			group.cost.refuse(usageUnattributed)
		}
		sections.Lines = append(sections.Lines, usageLineReport{key, group.tokens, len(group.seats),
			partialUsageSeats(group.seats), group.cost.document()})
	}
	for _, key := range slices.Sorted(maps.Keys(drivers)) {
		group := drivers[key]
		row := usageProviderReport{Driver: key, Totals: group.tokens, Seats: slices.Sorted(maps.Keys(group.seats)),
			Partial: partialUsageSeats(group.seats), Unavailable: group.cost.reasonsList()}
		if len(row.Unavailable) == 0 {
			row.Cost = &usageProviderCost{group.cost.micros}
		}
		sections.Providers = append(sections.Providers, row)
	}
	return sections, lines, nil
}

func assembleUsageSeat(seat usageSeat, models, lines map[string]*usageGroup, table *pricing.Table, now uint64) (usageSeatReport, *operationError) {
	report := usageSeatReport{UsageLabel: seat.Label, Totals: seat.Totals, Series: seat.Series, Coverage: seat.Coverage}
	membership := map[string]bool{}
	var total usageCostTally
	for _, model := range seat.Models {
		group, valid := addUsageGroup(models, model.ID, seat, model.Tokens)
		if !valid {
			return usageSeatReport{}, invalidUsage("model total")
		}
		if group.cacheWrites == nil || model.Write == nil {
			group.cacheWrites = nil
		} else {
			sum := *group.cacheWrites + *model.Write
			if !core.ValidJSSafeInteger(sum) {
				return usageSeatReport{}, invalidUsage("model total")
			}
			group.cacheWrites = &sum
		}
		var share usageCostTally
		if quote, reason := model.quote(table, now); reason != "" {
			share.refuse(string(reason))
		} else {
			share.micros, share.floor = quote.USDMicros, quote.LowerBound
			if group.priceRow == nil && quote.Row != nil {
				group.priceRow = quote.Row
			}
		}
		group.cost.merge(share)
		if model.Tokens != (UsageTokens{}) {
			total.merge(share)
		}
		report.ByModel = append(report.ByModel, usageByModel{model.Tokens, model.Write, model.ID, share.document()})
		line := usageLine(model.ID)
		membership[line] = true
		if _, valid := addUsageGroup(lines, line, seat, model.Tokens); !valid {
			return usageSeatReport{}, invalidUsage("usage total")
		}
	}
	if seat.Remainder != (UsageTokens{}) {
		total.refuse(usageUnattributed)
		membership[usageUnattributed] = true
		if len(seat.Models) > 0 {
			report.Unattributed = &seat.Remainder
		}
		if _, valid := addUsageGroup(lines, usageUnattributed, seat, seat.Remainder); !valid {
			return usageSeatReport{}, invalidUsage("usage total")
		}
	}
	report.UsageCosts = total.document()
	report.Lines = append([]string{}, slices.Sorted(maps.Keys(membership))...)
	return report, nil
}

func groupUsageProviders(seat usageSeat, groups map[string]*usageGroup, table *pricing.Table, now uint64) (UsageTokens, *operationError) {
	remainder := seat.Totals
	for _, driver := range seat.Drivers {
		var valid bool
		remainder, valid = remainder.subtract(driver.Tokens)
		if !valid {
			return UsageTokens{}, invalidUsage("driver attribution")
		}
		if driver.Tokens == (UsageTokens{}) {
			continue
		}
		group, valid := addUsageGroup(groups, driver.ID, seat, driver.Tokens)
		if !valid || !core.ValidJSSafeInteger(group.tokens.Input+group.tokens.Output) {
			return UsageTokens{}, invalidUsage("provider total")
		}
		micros, reason := usageProviderInputCost(seat, table, now)
		if reason != "" {
			group.cost.refuse(reason)
		} else {
			group.cost.add(micros)
		}
	}
	return remainder, nil
}

func usageProviderInputCost(seat usageSeat, table *pricing.Table, now uint64) (uint64, string) {
	if len(seat.Drivers) != 1 || seat.Drivers[0].Tokens != seat.Totals {
		return 0, "driver_model_attribution_unknown"
	}
	if seat.Models == nil || seat.Remainder.Input != 0 {
		return 0, "model_attribution_unknown"
	}
	var micros uint64
	zero := uint64(0)
	for _, model := range seat.Models {
		quote, reason := table.Quote(model.ID, now, pricing.Tokens{Input: model.Tokens.Input, Write: &zero})
		if reason != "" {
			return 0, string(reason)
		}
		micros += quote.USDMicros
		if !core.ValidJSSafeInteger(micros) {
			return 0, "unsafe_cost"
		}
	}
	return micros, ""
}

func buildPriceExplanation(group *usageGroup, tableVersion string) *usagePriceExplanation {
	if len(group.cost.reasons) > 0 {
		return &usagePriceExplanation{
			TableVersion: tableVersion,
			Missing:      missingPriceCategory(group.cost.reasons),
		}
	}
	return &usagePriceExplanation{
		TableVersion: tableVersion,
		Row:          group.priceRow,
	}
}

func missingPriceCategory(reasons map[string]bool) string {
	for _, category := range []string{string(pricing.NoPrice), string(pricing.ClassPriceMissing)} {
		if reasons[category] {
			return category
		}
	}
	for _, reason := range slices.Sorted(maps.Keys(reasons)) {
		return reason
	}
	return ""
}

func formatUsagePriceExplanation(document usageDocument) []byte {
	var out strings.Builder
	if len(document.Usage.Models) == 0 {
		fmt.Fprintf(&out, "No models recorded in window (tableVersion=%s).\n", document.Pricing.Version)
		return []byte(out.String())
	}
	for _, model := range document.Usage.Models {
		exp := model.PriceExplanation
		if exp == nil {
			continue
		}
		if exp.Row != nil {
			effective := "null"
			if exp.Row.EffectiveFrom != nil {
				effective = *exp.Row.EffectiveFrom
			}
			fmt.Fprintf(&out, "%s: modelId=%s effectiveFrom=%s source=%s asOf=%s tableVersion=%s\n",
				model.ID, exp.Row.Model, effective, exp.Row.Source, exp.Row.AsOf, exp.TableVersion)
		} else {
			fmt.Fprintf(&out, "%s: missing=%s tableVersion=%s\n",
				model.ID, exp.Missing, exp.TableVersion)
		}
	}
	return []byte(out.String())
}
