package ops

import (
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The scoped Digest evidence as metric rows (overview/digest.rs).
type digestMetric struct {
	key      string
	amount   *string
	coverage string
	note     string
}

func (m digestMetric) amountText() string {
	if m.amount == nil {
		return "—"
	}
	return *m.amount
}

func (m digestMetric) paint(buffer *tui.Buffer, area tui.Rect, look Look) {
	amount := m.amountText()
	value := amount + m.coverage
	if m.note != "" {
		value += " (" + m.note + ")"
	}
	// Keep the amount before the redundant price-basis note.
	if clistyle.DisplayWidth(m.key)+clistyle.DisplayWidth(value)+3 > int(area.Width) {
		if trimmed, ok := strings.CutSuffix(amount, " at list price"); ok {
			value = trimmed + m.coverage
		}
	}
	tui.PaintLeft(buffer, tui.NewRect(area.X, area.Y, area.Width, min(area.Height, 1)),
		keyValueLine(keyValueRow{key: m.key, value: value, observed: m.amount != nil}, int(area.Width), look))
}

func digestCount(value uint64, exact bool) *string {
	switch {
	case exact:
		return ptr(strconv.FormatUint(value, 10))
	case value > 0:
		return ptr("~" + strconv.FormatUint(value, 10))
	}
	return nil
}

func (a *boardApp) digestRows(summary overviewSummary) [5]digestMetric {
	var held *string
	if summary.digestAvailable {
		held = digestCount(summary.held, summary.complete && summary.unknownHeld == 0)
	}
	exact := summary.digestAvailable && summary.complete && summary.unknownMode == 0
	var modes *string
	if summary.digestAvailable {
		counts := []*string{digestCount(uint64(summary.auto), exact), digestCount(uint64(summary.timed), exact), digestCount(uint64(summary.off), exact)}
		var parts []string
		any := false
		for _, count := range counts {
			if count == nil {
				parts = append(parts, "—")
			} else {
				parts, any = append(parts, *count), true
			}
		}
		if any {
			modes = ptr(strings.Join(parts, " · "))
		}
	}
	estimate := func(unit SavingsUnit) digestMetric {
		amount, coverage, note := savingsValue(summary.savings, unit)
		if unit == SavingsCost && amount == nil {
			coverage = ""
		}
		if !summary.complete && amount != nil {
			amount = ptr("~" + *amount)
		}
		key := "ctx avoided "
		if unit == SavingsCost {
			key = "cost avoided "
		}
		if !a.digestMatches() {
			return digestMetric{key: key + a.liveWindowLabel(), note: "unavailable"}
		}
		return digestMetric{key: key + summary.window.label(), amount: amount, coverage: coverage, note: note}
	}
	var prices *string
	if status, stale, ok := a.labels.digest(); ok && !stale && status.pricing != nil {
		prices = ptr(status.pricing.asOf)
	}
	return [5]digestMetric{
		{key: "held", amount: held},
		{key: "Auto · timed · Off", amount: modes},
		estimate(SavingsTokens),
		estimate(SavingsCost),
		{key: "prices as of", amount: prices},
	}
}
