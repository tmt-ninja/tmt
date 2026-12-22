// Package pricing owns Digest list-price quotations and the private price cache.
package pricing

import (
	_ "embed"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"maps"
	"math/bits"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

//go:generate cp ../../../../../extensions/tmt-digest/pricing/pricing-v2.json pricing-v2.json
//go:embed pricing-v2.json
var embedded []byte

const maxPriceFile = 32 * 1024
const unbilledModel = "codex-auto-review"
const unbilledSource = "https://github.com/tmt-ninja/tmt/blob/main/extensions/tmt-digest/contracts/digest-v1.md#unbilled-models"

// Rates states USD micros per million tokens; an absent class has no published price.
type Rates struct {
	Input  uint64  `json:"input"`
	Cached *uint64 `json:"cachedInput"`
	Write  *uint64 `json:"cacheWrite"`
	Output *uint64 `json:"output"`
}

type priceRow struct {
	Model         string  `json:"modelId"`
	EffectiveFrom *string `json:"effectiveFrom"`
	Rates         Rates   `json:"usdMicrosPerMillion"`
	Source        string  `json:"source"`
	AsOf          string  `json:"asOf"`
}

type Table struct {
	version string
	rows    []priceRow
}

// RateStarts returns the UTC millisecond instants where a model can change price.
func (table *Table) RateStarts() []uint64 {
	starts := make(map[uint64]bool)
	for _, row := range table.rows {
		if row.EffectiveFrom != nil {
			if midnight, err := time.Parse("2006-01-02", *row.EffectiveFrom); err == nil && midnight.UnixMilli() >= 0 {
				starts[uint64(midnight.UnixMilli())] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(starts))
}

type Tokens struct {
	Input, Cached, Write1h, Output uint64
	Write                          *uint64
}

type Reason string

const (
	NoPrice           Reason = "no_price"
	ClassPriceMissing Reason = "class_price_missing"
	Unsafe            Reason = "unsafe_cost"
)

type Quote struct {
	USDMicros        uint64      `json:"usdMicros"`
	Model            string      `json:"modelId"`
	ModelObserved    uint64      `json:"modelObservedAtMs"`
	PricingVersion   string      `json:"pricingVersion"`
	EffectiveFrom    *string     `json:"effectiveFrom"`
	Tokens           QuoteTokens `json:"tokens"`
	PerMillion       QuoteRates  `json:"usdMicrosPerMillion"`
	LowerBound       bool        `json:"lowerBound"`
	LowerBoundReason *string     `json:"lowerBoundReason"`
}

// PriceExplanation identifies the table version and row used by one quote lookup,
// or the reason pricing could not complete.
type PriceExplanation struct {
	PricingVersion string  `json:"pricingVersion"`
	Model          *string `json:"modelId"`
	EffectiveFrom  *string `json:"effectiveFrom"`
	Source         *string `json:"source"`
	AsOf           *string `json:"asOf"`
	Reason         *string `json:"reason"`
}

func explainReason(reason Reason) *string {
	text := string(reason)
	return &text
}

type QuoteTokens struct {
	Uncached uint64  `json:"uncachedInput"`
	Cached   uint64  `json:"cachedInput"`
	Write    *uint64 `json:"cacheWrite"`
	Write1h  uint64  `json:"cacheWrite1h"`
	Output   uint64  `json:"output"`
}
type QuoteRates struct {
	Rates
	Write1h *uint64 `json:"cacheWrite1h"`
}

func Provider(model string) string {
	switch {
	case strings.HasPrefix(model, "claude-"):
		return "anthropic"
	case strings.HasPrefix(model, "gemini-"):
		return "google"
	case strings.HasPrefix(model, "gpt-"), strings.HasPrefix(model, unbilledModel):
		return "openai"
	default:
		return ""
	}
}

func (table *Table) Quote(model string, at uint64, tokens Tokens) (Quote, Reason) {
	quote, _, reason := table.QuoteWithExplanation(model, at, tokens)
	return quote, reason
}

// QuoteWithExplanation prices tokens and returns the table row matched by that same lookup.
func (table *Table) QuoteWithExplanation(model string, at uint64, tokens Tokens) (Quote, PriceExplanation, Reason) {
	explanation := PriceExplanation{PricingVersion: table.version}
	fail := func(reason Reason) (Quote, PriceExplanation, Reason) {
		explanation.Reason = explainReason(reason)
		return Quote{}, explanation, reason
	}
	for _, value := range []uint64{tokens.Input, tokens.Cached, tokens.Output, at} {
		if !core.ValidJSSafeInteger(value) {
			return fail(Unsafe)
		}
	}
	write := uint64(0)
	if tokens.Write != nil {
		write = *tokens.Write
	}
	if !core.ValidJSSafeInteger(write) || tokens.Write1h > write {
		return fail(Unsafe)
	}
	row, found := table.rate(model, at)
	if !found {
		return fail(NoPrice)
	}
	modelID, source, asOf := row.Model, row.Source, row.AsOf
	explanation.Model, explanation.EffectiveFrom, explanation.Source, explanation.AsOf = &modelID, row.EffectiveFrom, &source, &asOf
	rate, effective := row.Rates, row.EffectiveFrom
	var hourRate *uint64
	var long uint64
	if Provider(model) == "anthropic" {
		amount := rate.Input * 2
		hourRate, long = &amount, tokens.Write1h
	}
	if tokens.Cached > tokens.Input || write > tokens.Input-tokens.Cached {
		return fail(Unsafe)
	}
	uncached := tokens.Input - tokens.Cached - write
	lower := tokens.Write == nil && uncached > 0 && (rate.Write == nil || *rate.Write != rate.Input)
	hi, lo := bits.Mul64(uncached, rate.Input)
	for _, item := range []struct {
		count uint64
		rate  *uint64
	}{{tokens.Cached, rate.Cached}, {write - long, rate.Write}, {long, hourRate}, {tokens.Output, rate.Output}} {
		if item.count == 0 {
			continue
		}
		if item.rate == nil {
			return fail(ClassPriceMissing)
		}
		top, bottom := bits.Mul64(item.count, *item.rate)
		var carry uint64
		lo, carry = bits.Add64(lo, bottom, 0)
		hi, _ = bits.Add64(hi, top, carry)
	}
	lo, carry := bits.Add64(lo, 500_000, 0)
	hi += carry
	if hi >= 1_000_000 {
		return fail(Unsafe)
	}
	micros, _ := bits.Div64(hi, lo, 1_000_000)
	if !core.ValidJSSafeInteger(micros) {
		return fail(Unsafe)
	}
	var lowerReason *string
	if lower {
		text := "cache_write_unreported"
		lowerReason = &text
	}
	return Quote{
		micros, model, at, table.version, effective,
		QuoteTokens{uncached, tokens.Cached, tokens.Write, long, tokens.Output},
		QuoteRates{rate, hourRate}, lower, lowerReason,
	}, explanation, ""
}

func (table *Table) rate(model string, at uint64) (priceRow, bool) {
	day := time.UnixMilli(int64(at)).UTC().Format(time.DateOnly)
	var current *priceRow
	found := false
	for i, row := range table.rows {
		if row.Model == model {
			found = true
			if row.EffectiveFrom == nil || *row.EffectiveFrom <= day {
				current = &table.rows[i]
			}
		}
	}
	if current != nil {
		return *current, true
	}
	if !found && model == unbilledModel {
		return priceRow{Model: unbilledModel, Rates: zeroRates(), Source: unbilledSource, AsOf: table.version}, true
	}
	return priceRow{}, false
}

func zeroRates() Rates {
	zero := uint64(0)
	return Rates{Cached: &zero, Write: &zero, Output: &zero}
}

var builtIn = sync.OnceValue(func() *Table {
	table := Parse(embedded)
	if table == nil {
		panic("the embedded Digest pricing file is invalid")
	}
	return table
})

func BuiltIn() *Table { return builtIn() }

func Parse(data []byte) *Table {
	if len(data) > maxPriceFile {
		return nil
	}
	var wire struct {
		Schema  string `json:"schema"`
		Version string `json:"version"`
		Basis   string `json:"basis"`
		Models  []struct {
			Model     string          `json:"modelId"`
			Effective json.RawMessage `json:"effectiveFrom"`
			Rates     struct {
				Input  *uint64         `json:"input"`
				Cached json.RawMessage `json:"cachedInput"`
				Write  json.RawMessage `json:"cacheWrite"`
				Output json.RawMessage `json:"output"`
			} `json:"usdMicrosPerMillion"`
			Source string `json:"source"`
			AsOf   string `json:"asOf"`
		} `json:"models"`
	}
	if jsonv2.Unmarshal(data, &wire, jsonv2.RejectUnknownMembers(true)) != nil ||
		wire.Schema != "tmt-digest-pricing-v2" || wire.Basis != "standard-list" || !validDay(wire.Version) ||
		len(wire.Models) == 0 || len(wire.Models) > 64 {
		return nil
	}
	table := &Table{version: wire.Version, rows: make([]priceRow, 0, len(wire.Models))}
	latest := map[string]string{}
	for _, row := range wire.Models {
		var start *string
		if jsonv2.Unmarshal(row.Effective, &start) != nil || (start != nil && !validDay(*start)) ||
			!validModel(row.Model) || !validSource(row.Source) || !validDay(row.AsOf) || row.AsOf > wire.Version ||
			row.Rates.Input == nil || !core.ValidJSSafeInteger(*row.Rates.Input) {
			return nil
		}
		cached, okCached := nullableRate(row.Rates.Cached)
		write, okWrite := nullableRate(row.Rates.Write)
		out, okOut := nullableRate(row.Rates.Output)
		if !okCached || !okWrite || !okOut {
			return nil
		}
		date := ""
		if start != nil {
			date = *start
		}
		if before, present := latest[row.Model]; present && date <= before {
			return nil
		}
		latest[row.Model] = date
		table.rows = append(table.rows, priceRow{row.Model, start, Rates{*row.Rates.Input, cached, write, out}, row.Source, row.AsOf})
	}
	return table
}

func nullableRate(raw json.RawMessage) (*uint64, bool) {
	var value *uint64
	if jsonv2.Unmarshal(raw, &value) != nil || (value != nil && !core.ValidJSSafeInteger(*value)) {
		return nil, false
	}
	return value, true
}

func validDay(text string) bool {
	day, err := time.Parse(time.DateOnly, text)
	return len(text) == 10 && err == nil && day.Year() >= 2000
}

func validModel(text string) bool {
	if len(text) < 1 || len(text) > 64 {
		return false
	}
	for _, ch := range text {
		if !('a' <= ch && ch <= 'z' || 'A' <= ch && ch <= 'Z' || '0' <= ch && ch <= '9' || strings.ContainsRune("._-", ch)) {
			return false
		}
	}
	return true
}

func validSource(text string) bool {
	return len(text) <= 256 && strings.HasPrefix(text, "https://") &&
		!strings.ContainsFunc(text, func(ch rune) bool { return ch < 0x21 || ch > 0x7e })
}
