package ops

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Unit-aware savings captions and money formatters (board/savings.rs) over
// a savings summary.

// savingsValue is a summary's amount in a unit, its coverage and the note
// about values that could not be combined.
func savingsValue(summary savingsSummary, unit SavingsUnit) (*string, string, string) {
	coverage := func(included int) string {
		if included < summary.total {
			return fmt.Sprintf(" (%d of %d)", included, summary.total)
		}
		return ""
	}
	switch unit {
	case SavingsPercent:
		percent := summary.percent
		switch {
		case percent.value != nil:
			return ptr(percentText(uint16(*percent.value)) + " of input"), coverage(percent.included), ""
		case percent.conflict:
			return nil, "", "intervals differ"
		}
		return nil, coverage(percent.included), ""
	case SavingsCost:
		cost := summary.cost
		switch {
		case cost.value != nil:
			return ptr(usdText(*cost.value) + " at list price"), coverage(cost.included), ""
		case cost.conflict:
			return nil, "", "prices differ"
		}
		return nil, coverage(cost.included), ""
	}
	if summary.tokens == nil {
		return nil, coverage(summary.included), ""
	}
	return ptr(sourceTokens(*summary.tokens)), coverage(summary.included), ""
}

// savingsCaption is the shared secondary caption; only a combination note
// yields to width.
func savingsCaption(summary savingsSummary, window DigestWindow, unit SavingsUnit, width int) string {
	value, coverage, note := savingsValue(summary, unit)
	shown := "—"
	if value != nil {
		shown = *value
	}
	build := func(label, note string) string {
		text := label + " " + window.label() + ": " + shown + coverage
		if note != "" {
			text += " (" + note + ")"
		}
		return text
	}
	if full := build("Est. ctx avoided", note); clistyle.DisplayWidth(full) <= width {
		return full
	}
	if short := build("Est. avoided", note); clistyle.DisplayWidth(short) <= width {
		return short
	}
	return build("Est. avoided", "")
}

// compactSavingsCaption is the focus variant: present only when the whole
// amount, window and coverage fit.
func compactSavingsCaption(summary savingsSummary, window DigestWindow, unit SavingsUnit, width int) (string, bool) {
	value, coverage, note := savingsValue(summary, unit)
	if value == nil {
		return "", false
	}
	shown := *value
	if trimmed, ok := strings.CutSuffix(shown, " at list price"); ok {
		shown = trimmed
	} else if trimmed, ok := strings.CutSuffix(shown, " of input"); ok {
		shown = trimmed
	}
	shown = strings.TrimPrefix(shown, "≈ ")
	text := "≈" + window.label() + ": " + shown + coverage
	if note != "" {
		text += " (" + note + ")"
	}
	return text, clistyle.DisplayWidth(text) <= width
}

// percentText is a whole percent, half up; a nonzero share below one
// percent never reads as zero.
func percentText(basisPoints uint16) string {
	switch {
	case basisPoints == 0:
		return "0%"
	case basisPoints < 50:
		return "<1%"
	}
	return strconv.Itoa((int(basisPoints)+50)/100) + "%"
}

// usdText is a list-price estimate to the cent, half up.
func usdText(micros uint64) string {
	if micros == 0 {
		return "$0.00"
	}
	cents := (micros + 5_000) / 10_000
	if cents == 0 {
		return "< $0.01"
	}
	dollars := strconv.FormatUint(cents/100, 10)
	var grouped strings.Builder
	for index, digit := range dollars {
		if index > 0 && (len(dollars)-index)%3 == 0 {
			grouped.WriteByte(',')
		}
		grouped.WriteRune(digit)
	}
	return fmt.Sprintf("≈ $%s.%02d", grouped.String(), cents%100)
}

// usdCompact fits a seven-cell column.
func usdCompact(micros uint64) string {
	if micros == 0 {
		return "$0"
	}
	cents := (micros + 5_000) / 10_000
	if cents == 0 {
		return "<$0.01"
	}
	dollars := cents / 100
	scaled := func(unit uint64, suffix string) string {
		tenths := (dollars*10 + unit/2) / unit
		if tenths < 100 {
			return fmt.Sprintf("%d.%d%s", tenths/10, tenths%10, suffix)
		}
		return fmt.Sprintf("%d%s", (dollars+unit/2)/unit, suffix)
	}
	var amount string
	switch {
	case dollars <= 9:
		amount = fmt.Sprintf("%d.%02d", dollars, cents%100)
	case dollars <= 99:
		tenths := (cents + 5) / 10
		amount = fmt.Sprintf("%d.%d", tenths/10, tenths%10)
	case dollars <= 999:
		amount = strconv.FormatUint(dollars, 10)
	case dollars <= 999_999:
		amount = scaled(1_000, "k")
	default:
		amount = scaled(1_000_000, "M")
	}
	return "≈$" + amount
}

func (a *boardApp) savingsUnit() SavingsUnit {
	if snapshot := a.snapshot(); snapshot != nil {
		return snapshot.Preferences.SavingsUnit
	}
	return SavingsTokens
}

// digestSavings sums the identities' savings in the Digest window.
func (a *boardApp) digestSavings(identities []string) savingsSummary {
	if !a.digestMatches() {
		return summarizeSavings(nil, false, false, identities, a.digestWindow)
	}
	status, stale, held := a.labels.digest()
	return summarizeSavings(status, stale, held, identities, a.digestWindow)
}

func (a *boardApp) compactSavingsCaption(summary savingsSummary, width int) (string, bool) {
	return compactSavingsCaption(summary, a.digestWindow, a.savingsUnit(), width)
}

func (a *boardApp) openDigestWindow() {
	a.openLiveWindow(tui.Rect{})
	a.menu.anchor = nil
}

// Hold the selected row and the price sources together while Evidence is open.
func (a *boardApp) openEstimateBasis() { a.showEstimateBasis(false) }

func (a *boardApp) showEstimateBasis(all bool) {
	var ids []string
	title := "All agents"
	for _, row := range a.rows() {
		if row.Target.Kind != TargetMember {
			continue
		}
		if !all && a.workspace.Selected != nil && *a.workspace.Selected == row.Target {
			title = singleLine(row.Title)
			ids = []string{row.Target.Identity}
			break
		}
		ids = append(ids, row.Target.Identity)
	}
	summary := a.digestSavings(ids)
	lines := []string{title + " · " + a.liveWindowLabel(), savingsCaption(summary, a.digestWindow, a.savingsUnit(), 90)}
	if a.tab == TabActivity {
		report := a.activitySavings(ids)
		lines = []string{title + " · Digest " + a.reportWindow().label(), savingsCaption(report, a.reportWindow(), a.activityUnit(), 90)}
		if a.showImpact() {
			other := SavingsCost
			if a.activityUnit() == SavingsCost {
				other = SavingsTokens
			}
			lines = append(lines, savingsCaption(report, a.reportWindow(), other, 90))
		}
	} else if !a.digestMatches() {
		lines[1] = "Savings unavailable for " + a.liveWindowLabel()
	}
	if a.tab == TabActivity {
		if data, ok := a.labels.settledReport(a.reportWindow()).counts(ids); ok {
			lines = append(lines, "Delivery history · "+a.reportWindow().label())
			lines = append(lines, "", fmt.Sprintf("%d settled messages → %d deliveries.", data.messages, data.batches))
			if data.measured != 0 {
				net, _ := data.wakeLabel()
				lines = append(lines, fmt.Sprintf("%d idle arrivals minus %d deliveries with known phases: %s.", data.idle, data.measured, net))
			}
			lines = append(lines, "A busy member can absorb queued messages. A smaller delivery count alone does not measure wake-ups.")
			if data.measured != data.batches || !data.complete {
				lines = append(lines, "Partial coverage. Only deliveries with known arrival phases count toward wake-ups.")
			}
		}
	}
	sources := []string{}
	status, stale, _ := a.labels.digest()
	if status != nil {
		observed := "Status observed: " + time.UnixMilli(int64(status.observedAtMS)).UTC().Format(time.RFC3339)
		if stale {
			observed += " (stale)"
		}
		lines = append(lines, observed)
	}
	if status == nil || status.pricing == nil {
		lines = append(lines, "Price table unavailable.")
	} else {
		p := status.pricing
		lines = append(lines, "Price table: "+p.version+" · "+p.asOf+" · "+p.basis+" · "+p.origin)
		for _, rate := range p.shown(time.UnixMilli(int64(a.nowMS)).UTC().Format(time.DateOnly)) {
			line := rate.model.modelID + " · " + usdText(rate.model.perMillionInput) + " per million input tokens"
			if rate.starts != nil {
				line += " starting " + *rate.starts
			}
			lines = append(lines, line)
		}
		for _, model := range p.models {
			if !slices.Contains(sources, model.source) {
				sources = append(sources, model.source)
			}
		}
		lines = append(lines, sources...)
	}
	lines = append(lines, "Digest estimates how many input tokens it kept out of context. Cost uses list prices for uncached input.", "Esc close · y copy price sources")
	a.orch.jobText = &activityJobText{title: "Estimate basis · Evidence", text: sanitize(strings.Join(lines, "\n")), sources: sources}
}
