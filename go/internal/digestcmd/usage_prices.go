package digestcmd

import (
	"bytes"
	"maps"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest/pricing"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// modelPrices keeps what one model's quotes found: the rows they selected and
// why any of them was refused. Every entry comes from a quote that priced the
// report, so the explanation never looks a price up again.
type modelPrices struct {
	rows    map[string]pricing.Row
	missing map[pricing.Reason]bool
}

type priceLog map[string]modelPrices

func (log priceLog) model(id string) modelPrices {
	prices, found := log[id]
	if !found {
		prices = modelPrices{map[string]pricing.Row{}, map[pricing.Reason]bool{}}
		log[id] = prices
	}
	return prices
}

// record keeps one quote's row and refusal.
func (log priceLog) record(id string, quote pricing.Quote, reason pricing.Reason) {
	prices := log.model(id)
	if quote.Row != nil {
		start := ""
		if quote.Row.EffectiveFrom != nil {
			start = *quote.Row.EffectiveFrom
		}
		prices.rows[start] = *quote.Row
	}
	if reason != "" {
		prices.missing[reason] = true
	}
}

func (log priceLog) merge(other priceLog) {
	for id, prices := range other {
		merged := log.model(id)
		maps.Copy(merged.rows, prices.rows)
		maps.Copy(merged.missing, prices.missing)
	}
}

type priceExplanation struct {
	Model   string           `json:"modelId"`
	Rows    []pricing.Row    `json:"rows"`
	Missing []pricing.Reason `json:"missing"`
}

// explain lists models by id, each with its rows by start date.
func (log priceLog) explain() []priceExplanation {
	result := make([]priceExplanation, 0, len(log))
	for _, id := range slices.Sorted(maps.Keys(log)) {
		entry := priceExplanation{id, []pricing.Row{}, append([]pricing.Reason{}, slices.Sorted(maps.Keys(log[id].missing))...)}
		for _, start := range slices.Sorted(maps.Keys(log[id].rows)) {
			entry.Rows = append(entry.Rows, log[id].rows[start])
		}
		result = append(result, entry)
	}
	return result
}

// priceText is the report's --explain-price output without --json.
func priceText(document usageDocument, models []priceExplanation, term clistyle.Terminal) ([]byte, *operationError) {
	var out bytes.Buffer
	out.WriteString(clistyle.Escape("Price table "+document.Pricing.Version+" ("+document.Pricing.Origin+")") + "\n")
	table := clistyle.NewTable(clistyle.ColumnFixed, clistyle.ColumnFixed, clistyle.ColumnFixed, clistyle.ColumnFixed, clistyle.ColumnFixed)
	cells := func(values ...string) {
		row := make([]clistyle.Cell, 5)
		for i, value := range values {
			row[i].Text = value
		}
		table.AddRow(row...)
	}
	for _, model := range models {
		for _, reason := range model.Missing {
			cells(model.Model, string(reason))
		}
		for _, row := range model.Rows {
			start := "none"
			if row.EffectiveFrom != nil {
				start = *row.EffectiveFrom
			}
			cells(row.Model, "effectiveFrom "+start, "asOf "+row.AsOf, "table "+row.TableVersion, row.Source)
		}
	}
	if len(models) == 0 {
		out.WriteString("No model usage was read.\n")
	} else if err := table.Write(&out, term); err != nil {
		return nil, &operationError{"DIGEST_OUTPUT_INVALID", err.Error()}
	}
	for _, warning := range document.Warnings {
		// Only these sections can leave a model out of the list above.
		switch warning.Section {
		case "usage", "spend", "retired":
			out.WriteString(clistyle.Escape("Incomplete: "+warning.Message+" ("+warning.Code+")") + "\n")
		}
	}
	return out.Bytes(), nil
}
