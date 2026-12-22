package digestcmd

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest/pricing"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// priceTrace keeps the outcomes of one model's quotes: the rows that priced its
// tokens and the reasons quotes gave no cost. It never looks a price up.
type priceTrace struct {
	rows    map[string]explainedRow
	missing map[string]bool
}

type explainedRow struct {
	Model          string  `json:"modelId"`
	EffectiveFrom  *string `json:"effectiveFrom"`
	Source         string  `json:"source"`
	AsOf           string  `json:"asOf"`
	PricingVersion string  `json:"pricingVersion"`
}

func (t *priceTrace) note(quote pricing.Quote, reason pricing.Reason) {
	if reason != "" {
		if t.missing == nil {
			t.missing = make(map[string]bool)
		}
		t.missing[string(reason)] = true
		return
	}
	if t.rows == nil {
		t.rows = make(map[string]explainedRow)
	}
	// A report uses one table, where a model has one row per start date.
	start := ""
	if quote.EffectiveFrom != nil {
		start = *quote.EffectiveFrom
	}
	t.rows[start] = explainedRow{quote.Model, quote.EffectiveFrom, quote.Source, quote.AsOf, quote.PricingVersion}
}

func (t *priceTrace) merge(other *priceTrace) {
	if t.rows == nil {
		t.rows = make(map[string]explainedRow)
	}
	if t.missing == nil {
		t.missing = make(map[string]bool)
	}
	maps.Copy(t.rows, other.rows)
	maps.Copy(t.missing, other.missing)
}

type explainedModel struct {
	ID      string         `json:"modelId"`
	Rows    []explainedRow `json:"rows"`
	Missing []string       `json:"missing"`
}

func (t *priceTrace) explain(model string) explainedModel {
	result := explainedModel{ID: model, Rows: []explainedRow{}, Missing: append([]string{}, slices.Sorted(maps.Keys(t.missing))...)}
	for _, start := range slices.Sorted(maps.Keys(t.rows)) {
		result.Rows = append(result.Rows, t.rows[start])
	}
	return result
}

type priceExplanation struct {
	Usage []explainedModel `json:"usage"`
	Spend []explainedModel `json:"spend,omitzero"`
}

func explainPrices(document usageDocument) *priceExplanation {
	result := &priceExplanation{Usage: make([]explainedModel, 0, len(document.Usage.Models))}
	for _, model := range document.Usage.Models {
		result.Usage = append(result.Usage, model.prices.explain(model.ID))
	}
	if document.Spend != nil {
		result.Spend = []explainedModel{}
		for _, id := range slices.Sorted(maps.Keys(document.Spend.prices)) {
			trace := document.Spend.prices[id]
			// A model whose segments were all dropped was never quoted.
			if len(trace.rows)+len(trace.missing) != 0 {
				result.Spend = append(result.Spend, trace.explain(id))
			}
		}
	}
	return result
}

// explanationText lists the explanation for people. Exchange and limit warnings
// do not affect prices, so only the usage and spend reads are repeated here.
func (document usageDocument) explanationText() []byte {
	var out strings.Builder
	fmt.Fprintf(&out, "Price table %s (%s)\n", document.Pricing.Version, document.Pricing.Origin)
	writeExplainedModels(&out, "Usage", document.Explanation.Usage)
	if document.Explanation.Spend != nil {
		writeExplainedModels(&out, "Spend", document.Explanation.Spend)
	}
	for _, warning := range document.Warnings {
		switch warning.Section {
		case "usage", "retired", "spend":
			fmt.Fprintf(&out, "\nWarning (%s): %s (%s)\n", warning.Section, clistyle.Escape(warning.Message), clistyle.Escape(warning.Code))
		}
	}
	return []byte(out.String())
}

func writeExplainedModels(out *strings.Builder, title string, models []explainedModel) {
	fmt.Fprintf(out, "\n%s\n", title)
	if len(models) == 0 {
		out.WriteString("  no models recorded\n")
	}
	for _, model := range models {
		fmt.Fprintf(out, "  %s\n", clistyle.Escape(model.ID))
		for _, row := range model.Rows {
			start := "none"
			if row.EffectiveFrom != nil {
				start = *row.EffectiveFrom
			}
			fmt.Fprintf(out, "    price row %s, effectiveFrom %s, asOf %s, table %s\n      source %s\n",
				clistyle.Escape(row.Model), start, row.AsOf, row.PricingVersion, row.Source)
		}
		for _, reason := range model.Missing {
			fmt.Fprintf(out, "    missing: %s\n", reason)
		}
	}
}
