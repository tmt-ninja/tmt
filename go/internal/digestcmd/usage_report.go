package digestcmd

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest/pricing"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

const usageBatch = 16

type usageSpan struct {
	Since                *string
	Now, Window, Buckets uint64
	From, Through        *uint64
}

func selectUsageSpan(selected options, now time.Time) (usageSpan, *operationError) {
	if now.UnixMilli() < 0 || !core.ValidJSSafeInteger(uint64(now.UnixMilli())) {
		return usageSpan{}, &operationError{"DIGEST_CLOCK_INVALID", "Clock predates the Unix epoch"}
	}
	span := usageSpan{Now: uint64(now.UnixMilli())}
	if value := selected.values["from"]; value != "" {
		instant, err := time.Parse(time.RFC3339Nano, strings.ToUpper(value))
		if err != nil || instant.UnixMilli() < 0 || uint64(instant.UnixMilli()) > span.Now || span.Now-uint64(instant.UnixMilli()) > 32*usageDay {
			return usageSpan{}, &operationError{"DIGEST_INPUT_INVALID", "--from must be an instant within the last 32 days"}
		}
		from := uint64(instant.UnixMilli())
		through := span.Now - span.Now%5000
		to := through - through%usageSlot
		span.From, span.Through = &from, &through
		span.Window = max(subtract(to, (from+usageSlot-1)/usageSlot*usageSlot), usageSlot)
		span.Buckets = (span.Window + usageDay - 1) / usageDay
		return span, nil
	}
	since := selected.values["since"]
	switch since {
	case "1h":
		span.Window, span.Buckets = usageDay/24, 1
	case "7d":
		span.Window, span.Buckets = 7*usageDay, 7
	case "30d":
		span.Window, span.Buckets = 30*usageDay, 30
	default:
		since, span.Window, span.Buckets = "24h", usageDay, 24
	}
	span.Since = &since
	return span, nil
}

type usageWarning struct {
	Section string `json:"section"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type usageDocument struct {
	Rhythm            map[string]json.RawMessage `json:"rhythm,omitempty"`
	Version           int                        `json:"version"`
	Observed          uint64                     `json:"observedAtMs"`
	Since             *string                    `json:"since"`
	Window            *usageWindow               `json:"window"`
	Usage             usageSection               `json:"usage"`
	Limits            []usageLimit               `json:"limits"`
	LimitsUnavailable []usageLimitUnavailable    `json:"limitsUnavailable"`
	Credits           *usageCreditReport         `json:"credits"`
	Pricing           pricing.Document           `json:"pricing"`
	Exchange          *exchangeReport            `json:"exchange"`
	Warnings          []usageWarning             `json:"warnings"`
	Spend             *spendReport               `json:"spend,omitempty"`
	PriceExplanation  *[]priceExplanation        `json:"priceExplanation,omitempty"`
}

func (document *usageDocument) warn(section string, failure *operationError) {
	document.Warnings = append(document.Warnings, usageWarning{section, failure.Code, failure.Message})
}

// usageOutput is the one form the report prints. A nil explain keeps the report
// as it is; otherwise it explains prices, as text on this terminal unless json.
type usageOutput struct {
	csv     string
	json    bool
	explain *clistyle.Terminal
}

func (c coreClient) usageReport(ctx context.Context, span usageSpan, form usageOutput) ([]byte, *operationError) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	roster, failure := c.inventory(ctx)
	if failure != nil {
		return nil, failure
	}
	labels := make(map[string]UsageLabel, len(roster))
	for _, member := range roster {
		labels[member.ID] = UsageLabel{ID: member.ID, Name: member.Name}
	}
	document := usageDocument{Version: 1, Observed: span.Now, Since: span.Since, Warnings: []usageWarning{}}
	c.usageFlow(ctx, span, labels, &document)
	var prices pricing.Resolved
	var plan spendPlan
	var spendReasons []string
	if span.From != nil {
		prices = c.usagePrices(ctx)
		plan = planUsageSpend(*span.From, *span.Through-*span.Through%usageSlot, prices.Table)
		if c.usageRetired(ctx, plan.starts[0], labels, &document) {
			spendReasons = append(spendReasons, "retired_unread")
		}
	}
	ids := sortedUsageIDs(labels)
	var history usageHistory
	for batch := range slices.Chunk(ids, usageBatch) {
		part, failure := c.usageBatch(ctx, span, batch, labels)
		if failure != nil {
			document.warn("usage", failure)
			for _, id := range batch {
				history.Unavailable = append(history.Unavailable, usageUnavailable{UsageLabel: labels[id], Reason: "read_failed"})
			}
			continue
		}
		if history.Window == nil {
			history.Window = part.Window
		}
		history.Seats = append(history.Seats, part.Seats...)
		history.Unavailable = append(history.Unavailable, part.Unavailable...)
	}
	var accounts []usageAccountAnswer
	if data, failure := c.api(ctx, "consumption.limits", struct{}{}); failure == nil {
		accounts = usageLimitAnswers(data)
	} else if failure.Code != "API_INPUT_INVALID" {
		document.warn("limits", failure)
	}
	if span.From == nil {
		prices = c.usagePrices(ctx)
	} else {
		document.Spend = c.collectUsageSpend(ctx, plan, ids, span.Through, prices.Table, spendReasons, &document)
	}
	document.Window, document.Pricing = history.Window, prices.Document()
	section, lines, failure := assembleUsage(history, prices.Table, span.Now)
	if failure != nil {
		return nil, failure
	}
	document.Usage = section
	document.Credits = assembleUsageCredits(history.Seats)
	document.Limits, document.LimitsUnavailable = assembleUsageLimits(history.Seats, accounts, lines, span.Now)
	if form.csv != "" {
		return usageCSV(document, form.csv)
	}
	if form.explain != nil {
		log := priceLog{}
		log.merge(section.prices)
		if document.Spend != nil {
			log.merge(document.Spend.prices)
		}
		models := log.explain()
		if !form.json {
			return priceText(document, models, *form.explain)
		}
		document.PriceExplanation = &models
	}
	if span.Since != nil && *span.Since == "1h" {
		for batch := range slices.Chunk(ids, usageBatch) {
			data, fail := c.api(ctx, "digest.rhythm", map[string]any{"identityIds": batch, "fromMs": subtract(span.Now, span.Window), "toMs": span.Now})
			if fail != nil {
				document.warn("rhythm", fail)
				break
			}
			if json.Unmarshal(data, &document.Rhythm) != nil {
				document.warn("rhythm", invalidCoreDocument())
				break
			}
		}
	}
	body, err := output.Marshal(document)
	if err != nil {
		return nil, &operationError{"DIGEST_OUTPUT_INVALID", err.Error()}
	}
	return append(body, '\n'), nil
}

func (c coreClient) usagePrices(ctx context.Context) pricing.Resolved {
	root, _ := c.dataRoot(ctx)
	return pricing.ReadOnly(root)
}

func (c coreClient) usageFlow(ctx context.Context, span usageSpan, labels map[string]UsageLabel, document *usageDocument) {
	if span.Since == nil {
		document.warn("exchange", &operationError{"DIGEST_WINDOW_UNSUPPORTED", "Message flow is reported only for --since windows"})
		return
	}
	data, failure := c.capture(ctx, []string{"x", "flow", "--since", *span.Since, "--bucket", *span.Since, "--json"}, nil)
	if failure != nil {
		document.warn("exchange", failure)
		return
	}
	flow, failure := readFlow(data)
	if failure != nil {
		document.warn("exchange", failure)
		return
	}
	c.resolveUsageIDs(ctx, flow.outsiders(labels), labels, document, false)
	document.Exchange, failure = flow.report(labels)
	if failure != nil {
		document.warn("exchange", failure)
	}
}

func (c coreClient) resolveUsageIDs(ctx context.Context, ids []string, labels map[string]UsageLabel, document *usageDocument, requireName bool) {
	for batch := range slices.Chunk(ids, 256) {
		data, failure := c.api(ctx, "references.resolve", struct {
			IDs []string `json:"identityIds"`
		}{batch})
		if failure != nil {
			document.warn("labels", failure)
			continue
		}
		var reply struct {
			Identities []struct {
				Found   bool    `json:"found"`
				Name    *string `json:"name"`
				Retired bool    `json:"retired"`
			} `json:"identities"`
		}
		if json.Unmarshal(data, &reply) != nil || len(reply.Identities) != len(batch) {
			document.warn("labels", invalidUsage("reference lookup"))
			continue
		}
		for i, id := range batch {
			row := reply.Identities[i]
			if row.Found && (!requireName || row.Name != nil) {
				labels[id] = UsageLabel{id, row.Name, row.Retired}
			}
		}
	}
}

func (c coreClient) usageRetired(ctx context.Context, from uint64, labels map[string]UsageLabel, document *usageDocument) bool {
	data, failure := c.api(ctx, "consumption.retired", struct {
		From uint64 `json:"fromMs"`
	}{from})
	if failure != nil {
		document.warn("retired", failure)
		return true
	}
	var reply struct {
		IDs       []string `json:"identityIds"`
		From      *uint64  `json:"fromMs"`
		Truncated *bool    `json:"truncated"`
	}
	if json.Unmarshal(data, &reply) != nil || reply.IDs == nil || reply.From == nil || *reply.From != from || reply.Truncated == nil {
		document.warn("retired", invalidUsage("retired identity list"))
		return true
	}
	if *reply.Truncated {
		document.warn("retired", &operationError{"RETIRED_TRUNCATED", "Core listed only the first 256 retired identities"})
	}
	added := make([]string, 0, len(reply.IDs))
	for _, id := range reply.IDs {
		if _, listed := labels[id]; !listed {
			labels[id] = UsageLabel{ID: id, Retired: true}
			added = append(added, id)
		}
	}
	c.resolveUsageIDs(ctx, added, labels, document, true)
	return *reply.Truncated
}

func sortedUsageIDs(labels map[string]UsageLabel) []string {
	ids := make([]string, 0, len(labels))
	for id, row := range labels {
		if row.Name != nil || row.Retired {
			ids = append(ids, id)
		}
	}
	slices.SortFunc(ids, func(a, b string) int {
		first, second := labels[a].Name, labels[b].Name
		switch {
		case first == nil && second != nil:
			return -1
		case first != nil && second == nil:
			return 1
		case first != nil && second != nil:
			return cmp.Or(cmp.Compare(*first, *second), cmp.Compare(a, b))
		default:
			return cmp.Compare(a, b)
		}
	})
	return ids
}

func (c coreClient) historyAt(ctx context.Context, ids []string, windows []uint64, buckets uint64, through *uint64) (*usageHistoryWire, *operationError) {
	data, failure := c.api(ctx, "consumption.history", struct {
		IDs            []string `json:"identityIds"`
		Windows        []uint64 `json:"windowsMs"`
		Buckets        uint64   `json:"maxBuckets"`
		IncludeRetired bool     `json:"includeRetired"`
		Through        *uint64  `json:"throughMs,omitempty"`
	}{ids, windows, buckets, true, through})
	if failure != nil {
		return nil, failure
	}
	return readUsageHistory(data, ids)
}

func (c coreClient) usageBatch(ctx context.Context, span usageSpan, ids []string, labels map[string]UsageLabel) (usageHistory, *operationError) {
	windows := []uint64{span.Window}
	total, failure := c.historyAt(ctx, ids, windows, 1, span.Through)
	if failure != nil {
		return usageHistory{}, failure
	}
	series, failure := c.historyAt(ctx, ids, windows, span.Buckets, span.Through)
	if failure != nil {
		return usageHistory{}, failure
	}
	return joinUsageHistory(total, series, labels)
}

func (c coreClient) collectUsageSpend(ctx context.Context, plan spendPlan, ids []string, through *uint64, table *pricing.Table,
	reasons []string, document *usageDocument) *spendReport {
	var evidence []spendEvidence
	requests := plan.requests()
	for batch := range slices.Chunk(ids, usageBatch) {
		answers := make([]*usageHistoryWire, 0, len(requests))
		var failure *operationError
		for _, request := range requests {
			var result *usageHistoryWire
			result, failure = c.historyAt(ctx, batch, request.windows, request.buckets, through)
			if failure != nil {
				break
			}
			answers = append(answers, result)
		}
		if failure == nil {
			var seats []spendEvidence
			seats, failure = plan.read(answers, requests, len(batch))
			evidence = append(evidence, seats...)
		}
		if failure != nil {
			reasons = append(reasons, "usage_unreadable")
			document.warn("spend", failure)
		}
	}
	return plan.report(evidence, reasons, table)
}
