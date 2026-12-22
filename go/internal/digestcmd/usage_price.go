package digestcmd

import (
	"fmt"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// usagePriceText is --explain-price without --json: one entry per model, plus the
// usage warnings, so a failed read never looks like a window without models.
func usagePriceText(document usageDocument) []byte {
	var out strings.Builder
	fmt.Fprintf(&out, "Price rows (list price, %s table)\n", document.Pricing.Origin)
	if len(document.Usage.Models) == 0 {
		out.WriteString("No model usage was read.\n")
	}
	for _, model := range document.Usage.Models {
		id := clistyle.Escape(model.ID)
		if row := model.PriceRow; row != nil {
			from := "any date"
			if row.EffectiveFrom != nil {
				from = *row.EffectiveFrom
			}
			fmt.Fprintf(&out, "%s: row %s, effective from %s, as of %s, table %s\n  source %s\n",
				id, row.Model, from, row.AsOf, row.Version, row.Source)
		} else {
			fmt.Fprintf(&out, "%s: %s\n", id, strings.Join(model.PriceMissing, ", "))
		}
	}
	for _, seat := range document.Usage.Unavailable {
		if seat.Reason == "read_failed" {
			fmt.Fprintf(&out, "not read: %s\n", clistyle.Escape(seat.ID))
		}
	}
	for _, warning := range document.Warnings {
		if warning.Section == "usage" {
			fmt.Fprintf(&out, "warning: %s (%s)\n", clistyle.Escape(warning.Message), warning.Code)
		}
	}
	return []byte(out.String())
}
