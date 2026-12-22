package digestcmd

import (
	"maps"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest/pricing"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

const (
	usageSlot          = 300_000
	usageDay           = 86_400_000
	recentSpend        = 3_900_000
	recentSpendBuckets = 13
)

var spendPaces = [...]uint64{10_800_000, 21_600_000, usageDay}
var spendProviders = [...]string{"anthropic", "google", "openai"}

type spendPlan struct {
	Requested uint64
	From      uint64
	To        uint64
	starts    []uint64
}

func planUsageSpend(requested, to uint64, table *pricing.Table) spendPlan {
	from := min((requested+usageSlot-1)/usageSlot*usageSlot, to)
	starts := map[uint64]bool{from: true}
	earliest := from
	for _, pace := range spendPaces {
		start := subtract(to, pace)
		starts[start], earliest = true, min(earliest, start)
	}
	for _, start := range table.RateStarts() {
		if start > earliest && start < to {
			starts[start] = true
		}
	}
	return spendPlan{requested, from, to, slices.Sorted(maps.Keys(starts))}
}

type spendRead struct {
	windows []uint64
	buckets uint64
}

func (plan spendPlan) requests() []spendRead {
	var direct []uint64
	recent := false
	for _, start := range plan.starts {
		length := plan.To - start
		if length >= recentSpend {
			direct = append(direct, length)
		} else if length != 0 {
			recent = true
		}
	}
	var requests []spendRead
	for windows := range slices.Chunk(direct, 3) {
		requests = append(requests, spendRead{windows, 1})
	}
	if recent {
		requests = append(requests, spendRead{[]uint64{recentSpend}, recentSpendBuckets})
	}
	return requests
}

type spendAggregate struct {
	models       map[string]usageModel
	unattributed bool
	complete     bool
	retained     uint64
}

func (a *spendAggregate) add(bucket usageBucketWire) *operationError {
	totals, ok := bucket.tokens()
	if !ok {
		return invalidUsage("consumption bucket")
	}
	models, remainder, failure := usageModels(bucket.Models, totals)
	if failure != nil {
		return failure
	}
	a.unattributed = a.unattributed || remainder != (UsageTokens{})
	a.complete = a.complete && bucket.Complete
	for _, model := range models {
		prior, found := a.models[model.ID]
		if !found {
			a.models[model.ID] = model
			continue
		}
		prior.Tokens, ok = prior.Tokens.add(model.Tokens)
		if !ok {
			return invalidUsage("consumption attribution")
		}
		if prior.Write == nil || model.Write == nil {
			prior.Write, prior.Hour = nil, 0
		} else {
			sum := *prior.Write + *model.Write
			prior.Write, prior.Hour = &sum, prior.Hour+model.Hour
		}
		a.models[model.ID] = prior
	}
	return nil
}

func spendDifference(before, after usageModel) (usageModel, bool) {
	var ok bool
	before.Tokens, ok = before.Tokens.subtract(after.Tokens)
	if !ok {
		return usageModel{}, false
	}
	hour := before.Hour
	before.Hour = 0
	if before.Write == nil || after.Write == nil {
		before.Write = nil
		return before, true
	}
	if *before.Write < *after.Write {
		return usageModel{}, false
	}
	writes := *before.Write - *after.Write
	before.Write = &writes
	if hour >= after.Hour && hour-after.Hour <= writes {
		before.Hour = hour - after.Hour
	}
	return before, true
}

type spendEvidence map[uint64]spendAggregate

func (plan spendPlan) read(batch []*usageHistoryWire, requests []spendRead, count int) ([]spendEvidence, *operationError) {
	if len(batch) != len(requests) {
		return nil, invalidUsage("consumption history")
	}
	result := make([]spendEvidence, count)
	for i := range result {
		found := true
		for _, answer := range batch {
			found = found && answer.Identities[i].Found
		}
		if !found {
			continue
		}
		evidence := make(spendEvidence)
		for j, answer := range batch {
			request := requests[j]
			for _, length := range request.windows {
				window := spendWindow(answer.Identities[i].Windows, length, plan.To)
				if window == nil || (window.Available != nil && !safeUsageNumbers(window.Retained)) {
					return nil, invalidUsage("consumption window")
				}
				if request.buckets == recentSpendBuckets {
					failure := plan.readRecent(window, evidence)
					if failure != nil {
						return nil, failure
					}
					continue
				}
				if len(window.Buckets) != 1 {
					return nil, invalidUsage("consumption history")
				}
				row := newSpendAggregate(window)
				if failure := row.add(window.Buckets[0]); failure != nil {
					return nil, failure
				}
				evidence[plan.To-length] = row
			}
		}
		for _, start := range plan.starts {
			if _, exists := evidence[start]; !exists {
				evidence[start] = spendAggregate{complete: true, retained: plan.To}
			}
		}
		result[i] = evidence
	}
	return result, nil
}

func spendWindow(windows []usageWindowWire, length, to uint64) *usageWindowWire {
	for i, window := range windows {
		if window.Length != nil && *window.Length == length {
			if window.To != nil && *window.To == to {
				return &windows[i]
			}
			return nil
		}
	}
	return nil
}

func newSpendAggregate(window *usageWindowWire) spendAggregate {
	row := spendAggregate{models: make(map[string]usageModel), complete: window.Available != nil}
	if window.Available != nil {
		row.retained = *window.Retained
	}
	return row
}

func (plan spendPlan) readRecent(window *usageWindowWire, evidence spendEvidence) *operationError {
	if window.Buckets == nil {
		return invalidUsage("consumption series")
	}
	for _, start := range plan.starts {
		if plan.To-start >= recentSpend || start >= plan.To {
			continue
		}
		row := newSpendAggregate(window)
		for _, bucket := range window.Buckets {
			if !safeUsageNumbers(bucket.From) {
				return invalidUsage("consumption series")
			}
			if *bucket.From >= start {
				if failure := row.add(bucket); failure != nil {
					return failure
				}
			}
		}
		evidence[start] = row
	}
	return nil
}

type SpendValue struct {
	Micros     *uint64  `json:"usdMicros"`
	Complete   bool     `json:"complete"`
	LowerBound bool     `json:"lowerBound"`
	Reasons    []string `json:"reasons"`
}

type spendTally struct {
	usageCostTally
	models   map[string]*priceTrace
	unpriced bool
}

func (t spendTally) value() SpendValue {
	value := SpendValue{Complete: len(t.reasons) == 0, Reasons: t.reasonsList()}
	if !t.unpriced {
		value.Micros = &t.micros
		value.LowerBound = !value.Complete
	}
	return value
}

// trace lists the model as a contributor and returns its price evidence.
func (t *spendTally) trace(model string) *priceTrace {
	trace := t.models[model]
	if trace == nil {
		trace = &priceTrace{}
		t.models[model] = trace
	}
	return trace
}

func (t *spendTally) quote(model usageModel, table *pricing.Table, at uint64) {
	quote, reason := model.quote(table, at)
	t.trace(model.ID).note(quote, reason)
	if reason != "" {
		t.refuse(string(reason))
		t.unpriced = true
		return
	}
	if quote.LowerBound {
		t.refuse("cache_write_unreported")
	}
	if !core.ValidJSSafeInteger(t.micros+quote.USDMicros) || t.unpriced {
		t.refuse("unsafe_cost")
		t.unpriced = true
		return
	}
	t.micros += quote.USDMicros
}

func (plan spendPlan) values(start uint64, evidence []spendEvidence, reasons []string, table *pricing.Table) map[string]*spendTally {
	values := make(map[string]*spendTally, len(spendProviders))
	shared := map[string]bool{}
	for _, reason := range reasons {
		shared[reason] = true
	}
	for _, provider := range spendProviders {
		values[provider] = &spendTally{models: map[string]*priceTrace{}}
	}
	for _, seat := range evidence {
		if seat == nil {
			continue
		}
		whole := seat[start]
		if !whole.complete {
			shared["coverage_partial"] = true
		}
		if whole.retained > start {
			shared["before_retention"] = true
		}
		if whole.unattributed {
			shared["unattributed"] = true
		}
		for i, from := range plan.starts {
			if from < start {
				continue
			}
			before := seat[from].models
			var after map[string]usageModel
			if i+1 < len(plan.starts) {
				after = seat[plan.starts[i+1]].models
			}
			for model := range after {
				if _, exists := before[model]; !exists {
					droppedSpendSplit(values, shared, model)
				}
			}
			for _, id := range slices.Sorted(maps.Keys(before)) {
				segment := before[id]
				if later, exists := after[id]; exists {
					var valid bool
					segment, valid = spendDifference(segment, later)
					if !valid {
						droppedSpendSplit(values, shared, id)
						continue
					}
				}
				if segment.Tokens == (UsageTokens{}) {
					continue
				}
				if value := values[pricing.Provider(id)]; value != nil {
					value.quote(segment, table, from)
				} else {
					shared["unmapped_model"] = true
				}
			}
		}
	}
	for _, value := range values {
		for reason := range shared {
			value.refuse(reason)
		}
	}
	return values
}

func droppedSpendSplit(values map[string]*spendTally, shared map[string]bool, model string) {
	if value := values[pricing.Provider(model)]; value != nil {
		value.refuse("attribution_split_dropped")
		value.trace(model)
	} else {
		shared["unmapped_model"] = true
	}
}

type spendPaceReport struct {
	SpendValue
	Window uint64 `json:"windowMs"`
	From   uint64 `json:"fromMs"`
	To     uint64 `json:"toMs"`
}

type spendProviderReport struct {
	Provider string            `json:"provider"`
	From     uint64            `json:"fromMs"`
	To       uint64            `json:"toMs"`
	Models   []string          `json:"models"`
	Total    SpendValue        `json:"total"`
	Pace     []spendPaceReport `json:"pace"`
}

type spendReport struct {
	Requested uint64                `json:"requestedFromMs"`
	From      uint64                `json:"fromMs"`
	To        uint64                `json:"toMs"`
	Providers []spendProviderReport `json:"providers"`
	prices    map[string]*priceTrace
}

func (plan spendPlan) report(evidence []spendEvidence, reasons []string, table *pricing.Table) *spendReport {
	values := plan.values(plan.From, evidence, reasons, table)
	var paces [len(spendPaces)]map[string]*spendTally
	for i, pace := range spendPaces {
		paces[i] = plan.values(subtract(plan.To, pace), evidence, reasons, table)
	}
	report := &spendReport{Requested: plan.Requested, From: plan.From, To: plan.To,
		Providers: make([]spendProviderReport, 0, len(spendProviders)), prices: map[string]*priceTrace{}}
	for _, tallies := range append(paces[:], values) {
		for _, tally := range tallies {
			for model, trace := range tally.models {
				if report.prices[model] == nil {
					report.prices[model] = &priceTrace{}
				}
				report.prices[model].merge(trace)
			}
		}
	}
	for _, provider := range spendProviders {
		tally := values[provider]
		row := spendProviderReport{Provider: provider, From: plan.From, To: plan.To, Total: tally.value(),
			Models: append([]string{}, slices.Sorted(maps.Keys(tally.models))...), Pace: make([]spendPaceReport, 0, len(spendPaces))}
		for i, pace := range spendPaces {
			row.Pace = append(row.Pace, spendPaceReport{paces[i][provider].value(), pace, subtract(plan.To, pace), plan.To})
		}
		report.Providers = append(report.Providers, row)
	}
	return report
}
