package digestcmd

import (
	"bytes"
	"cmp"
	"maps"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest/pricing"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// usagePricer quotes a report's model shares from its one price table. When
// explained is set, it keeps what each of those quotes answered.
type usagePricer struct {
	table     *pricing.Table
	explained map[string]*priceUse
}

type priceUse struct {
	rows    map[string]priceRowUse
	reasons map[string]bool
}

type priceRowUse struct {
	Effective *string `json:"effectiveFrom"`
	Source    string  `json:"source"`
	AsOf      string  `json:"asOf"`
	Version   string  `json:"pricingVersion"`
}

type priceExplanation struct {
	Model       string        `json:"modelId"`
	Rows        []priceRowUse `json:"rows"`
	Unavailable []string      `json:"costUnavailable"`
}

func (prices usagePricer) quote(model usageModel, at uint64) (pricing.Quote, pricing.Reason) {
	quote, reason := prices.table.Quote(model.ID, at, pricing.Tokens{Input: model.Tokens.Input, Cached: model.Tokens.Cached,
		Write: model.Write, Write1h: model.Hour, Output: model.Tokens.Output})
	if prices.explained == nil {
		return quote, reason
	}
	use := prices.explained[model.ID]
	if use == nil {
		use = &priceUse{rows: map[string]priceRowUse{}, reasons: map[string]bool{}}
		prices.explained[model.ID] = use
	}
	if reason != "" {
		use.reasons[string(reason)] = true
	} else {
		row := priceRowUse{quote.EffectiveFrom, quote.Source, quote.AsOf, quote.PricingVersion}
		use.rows[row.start()] = row
	}
	return quote, reason
}

// start orders a model's rows; a row with no start date comes first.
func (row priceRowUse) start() string {
	if row.Effective == nil {
		return ""
	}
	return *row.Effective
}

// explanation is nil unless the report was asked to explain its prices.
func (prices usagePricer) explanation() []priceExplanation {
	if prices.explained == nil {
		return nil
	}
	models := make([]priceExplanation, 0, len(prices.explained))
	for _, id := range slices.Sorted(maps.Keys(prices.explained)) {
		use := prices.explained[id]
		rows := slices.AppendSeq(make([]priceRowUse, 0, len(use.rows)), maps.Values(use.rows))
		slices.SortFunc(rows, func(a, b priceRowUse) int { return cmp.Compare(a.start(), b.start()) })
		models = append(models, priceExplanation{id, rows,
			append([]string{}, slices.Sorted(maps.Keys(use.reasons))...)})
	}
	return models
}

// usagePriceText prints the document's price explanation for a person.
func usagePriceText(document usageDocument, term clistyle.Terminal) ([]byte, *operationError) {
	// Sources stay whole at every width, so they can be opened.
	term.Width = nil
	table := clistyle.NewTable(clistyle.ColumnFixed, clistyle.ColumnFixed, clistyle.ColumnFixed, clistyle.ColumnFixed, clistyle.ColumnFixed)
	for _, model := range document.PriceExplanation {
		for _, row := range model.Rows {
			effective := "no start date"
			if row.Effective != nil {
				effective = "effective from " + *row.Effective
			}
			table.AddRow(clistyle.Cell{Text: model.Model}, clistyle.Cell{Text: effective}, clistyle.Cell{Text: "as of " + row.AsOf},
				clistyle.Cell{Text: "table " + row.Version}, clistyle.Cell{Text: row.Source, Token: clistyle.TokenDim})
		}
		for _, reason := range model.Unavailable {
			table.AddRow(clistyle.Cell{Text: model.Model}, clistyle.Cell{Text: reason, Token: clistyle.TokenWarn}, clistyle.Cell{},
				clistyle.Cell{Text: "table " + document.Pricing.Version}, clistyle.Cell{})
		}
	}
	count := len(document.PriceExplanation)
	section := clistyle.ListSection{Title: "Prices used", Count: &count, Rows: table}
	if count == 0 {
		section.Note = "No model usage to price in this window"
	}
	var text bytes.Buffer
	err := clistyle.WriteList(&text, term, []clistyle.ListSection{section})
	for _, warning := range document.Warnings {
		// Only an unread usage section can leave a model out of the list.
		if err == nil && slices.Contains([]string{"usage", "retired", "spend"}, warning.Section) {
			err = clistyle.WriteWarning(&text, term, warning.Section+": "+warning.Message+" ("+warning.Code+")", "")
		}
	}
	if err != nil {
		return nil, &operationError{"DIGEST_OUTPUT_INVALID", err.Error()}
	}
	return text.Bytes(), nil
}
