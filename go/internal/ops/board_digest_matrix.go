package ops

import (
	"sort"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The Digest table by agent: its projection (overview/matrix.rs) and
// painter (digest_matrix.rs), one identity per row.

const digestMetrics = 6

var digestHeaders = [7]string{"AGENT", "MODE", "HELD", "TOK 1h", "CTX 1d", "% IN", "≈ $"}
var digestMetricCells = [digestMetrics]int{4, 5, 8, 8, 6, 8}

type digestMatrixRow struct {
	name   string
	values [digestMetrics]*string
}

type digestMatrix struct {
	rows []digestMatrixRow
	note string
}

func digestMatrixAgents(height uint16) int { return int(satSub16(height, 2)) }

func matrixEstimate(savings savingsSummary, complete bool) [3]*string {
	amount := func(value *string, included int) *string {
		if value != nil && (!complete || included < savings.total) {
			return ptr("~" + *value)
		}
		return value
	}
	var tokens, percent, cost *string
	if savings.tokens != nil {
		tokens = ptr(sourceTokens(*savings.tokens))
	}
	if savings.percent.value != nil {
		percent = ptr(percentText(uint16(*savings.percent.value)))
	}
	if savings.cost.value != nil {
		cost = ptr(strings.TrimPrefix(usdText(*savings.cost.value), "≈ "))
	}
	return [3]*string{amount(tokens, savings.included), amount(percent, savings.percent.included), amount(cost, savings.cost.included)}
}

type matrixProjection struct {
	height uint16
	rows   []digestMatrixRow
	usage  map[string]rateReading
}

func (p *matrixProjection) current(a *boardApp, ids []string) bool {
	for _, id := range ids {
		reading, ok := a.memberUsageNow(id)
		old, known := p.usage[id]
		if ok != known || ok && (old.tokens != reading.tokens || old.partial != reading.partial) {
			return false
		}
	}
	return true
}

func (p *matrixProjection) matrixTokens(ids []string, complete bool) *string {
	total, known, partial := uint64(0), 0, !complete
	for _, id := range ids {
		if reading, ok := p.usage[id]; ok {
			total, known = total+reading.tokens, known+1
			partial = partial || reading.partial
		} else {
			partial = true
		}
	}
	if known == 0 {
		return nil
	}
	return ptr(map[bool]string{true: "~", false: ""}[partial] + sourceTokens(total))
}

func (a *boardApp) projectDigestMatrix(height uint16) digestMatrix {
	summary := a.overviewSummary()
	ids := a.overview.ids
	p := &a.overview.matrix
	if p.rows == nil || p.height != height || !p.current(a, ids) {
		*p = matrixProjection{height: height, usage: make(map[string]rateReading, len(ids))}
		for _, id := range ids {
			if u, ok := a.memberUsageNow(id); ok {
				p.usage[id] = u
			}
		}
		p.rows = a.digestMatrixRows(p, summary, ids)
	}
	// Track the actual readings shown without three clock callbacks per member.
	shown := *p
	a.markAt("", func() string {
		if !shown.current(a, ids) {
			return "changed"
		}
		return ""
	})
	rows := p.rows
	destination := "Digest for all"
	if a.input == nil {
		bindings := a.bindings()
		for _, event := range sortedEvents(bindings) {
			if uiIs(bindings[event], "Activity") {
				destination = keyLabel(event) + " Digest for all"
				break
			}
		}
	}
	return digestMatrix{rows: rows, note: "all + top " + strconv.Itoa(len(rows)-1) + " by TOK · " + destination}
}

func (a *boardApp) digestMatrixRows(p *matrixProjection, summary overviewSummary, ids []string) []digestMatrixRow {
	snapshot := a.snapshot()
	status, stale, held := a.labels.digest()
	var digest *digestStatus
	if held && !stale {
		digest = status
	}
	var allMode *string
	if summary.digestAvailable && summary.unknownMode == 0 {
		var present []string
		for _, mode := range []struct {
			count int
			name  string
		}{{summary.auto, "Auto"}, {summary.timed, "timed"}, {summary.off, "Off"}} {
			if mode.count > 0 {
				present = append(present, mode.name)
			}
		}
		partial := map[bool]string{true: "", false: "~"}[summary.complete]
		switch {
		case len(present) == 1:
			allMode = ptr(partial + present[0])
		case len(present) == 0 && summary.complete:
			allMode = ptr("0")
		default:
			allMode = ptr(partial + "mixed")
		}
	}
	var allHeld *string
	if digest != nil {
		if summary.complete && summary.unknownHeld == 0 {
			allHeld = ptr(strconv.FormatUint(summary.held, 10))
		} else if summary.held > 0 {
			allHeld = ptr("~" + strconv.FormatUint(summary.held, 10))
		}
	}
	// The fixed caption is 24h; another supplier window never relabels it.
	estimate := matrixEstimate(summarizeSavings(status, stale, held, ids, DigestDay), summary.complete)
	rows := []digestMatrixRow{{name: "all", values: [digestMetrics]*string{allMode, allHeld, p.matrixTokens(ids, summary.complete), estimate[0], estimate[1], estimate[2]}}}
	type rankedID struct {
		id     string
		tokens uint64
	}
	var ranked []rankedID
	for _, id := range ids {
		if reading, ok := p.usage[id]; ok {
			ranked = append(ranked, rankedID{id, reading.tokens})
		}
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		x, y := ranked[i], ranked[j]
		if x.tokens != y.tokens {
			return x.tokens > y.tokens
		}
		nx, ny := snapshot.Roster.Members[x.id].Name, snapshot.Roster.Members[y.id].Name
		if nx != ny {
			return nx < ny
		}
		return x.id < y.id
	})
	for _, entry := range ranked[:min(len(ranked), digestMatrixAgents(p.height))] {
		var mode, heldCount *string
		if digest != nil {
			if member, ok := digest.members[entry.id]; ok {
				switch member.mode {
				case digestAuto:
					mode = ptr("Auto")
				case digestOff:
					mode = ptr("Off")
				default:
					mode = ptr(member.settingValue)
				}
				if member.heldCount != nil {
					heldCount = ptr(strconv.FormatUint(*member.heldCount, 10))
				}
			}
		}
		estimate := matrixEstimate(summarizeSavings(status, stale, held, []string{entry.id}, DigestDay), true)
		rows = append(rows, digestMatrixRow{name: snapshot.Roster.Members[entry.id].Name,
			values: [digestMetrics]*string{mode, heldCount, p.matrixTokens([]string{entry.id}, true), estimate[0], estimate[1], estimate[2]}})
	}
	return rows
}

func digestMatrixWidths(width uint16, rows []digestMatrixRow) (int, [digestMetrics]int, bool) {
	var minimum, metrics [digestMetrics]int
	for column := range digestMetrics {
		minimum[column] = max(clistyle.DisplayWidth(digestHeaders[column+1]), 1)
		for _, row := range rows {
			if value := row.values[column]; value != nil {
				minimum[column] = max(minimum[column], clistyle.DisplayWidth(*value))
			}
		}
	}
	const gutters = 2 + digestMetrics
	available := int(width) - (gutters + 1)
	sum := func(values [digestMetrics]int) int {
		total := 0
		for _, value := range values {
			total += value
		}
		return total
	}
	if available < 0 || sum(minimum) > available {
		return 0, metrics, false
	}
	for column := range digestMetrics {
		metrics[column] = max(digestMetricCells[column], minimum[column])
	}
	for sum(metrics)+clistyle.DisplayWidth(digestHeaders[0]) > available {
		shrunk := false
		for column := digestMetrics - 1; column >= 0; column-- {
			if metrics[column] > minimum[column] {
				metrics[column]--
				shrunk = true
				break
			}
		}
		if !shrunk {
			break
		}
	}
	return int(width) - gutters - sum(metrics), metrics, true
}

func paintDigestMatrix(buffer *tui.Buffer, area tui.Rect, rows []digestMatrixRow, look Look) bool {
	nameCells, metrics, ok := digestMatrixWidths(area.Width, rows)
	if !ok {
		paintEmptyState(buffer, area, " Widen pane for Digest values.", nil, look)
		return false
	}
	fitText := func(text string, width int, align clistyle.Align) string {
		return tui.FitLine(singleLine(text), uint16(width), tui.TruncateFlow(), align)
	}
	for row := 0; row < min(int(area.Height), len(rows)+1); row++ {
		var value *digestMatrixRow
		if row > 0 {
			value = &rows[row-1]
		}
		emphasis := func(style tui.Style) tui.Style {
			if row == 1 {
				return style.WithModifier(tui.ModifierBold)
			}
			return style
		}
		name, nameRole := digestHeaders[0], clistyle.RoleMuted
		if value != nil {
			name, nameRole = value.name, clistyle.RoleText
		}
		spans := []tui.Span{tui.RawSpan(" "), tui.StyledSpan(fitText(name, nameCells, clistyle.AlignLeft), emphasis(look.role(nameRole)))}
		for column, cells := range metrics {
			var text *string
			if row == 0 {
				text = &digestHeaders[column+1]
			} else if value != nil {
				text = value.values[column]
			}
			role := clistyle.RoleText
			switch {
			case row == 0:
				role = clistyle.RoleMuted
			case text == nil:
				role = clistyle.RoleDim
			}
			shown := "—"
			if text != nil {
				shown = *text
			}
			spans = append(spans, tui.RawSpan(" "), tui.StyledSpan(fitText(shown, cells, clistyle.AlignRight), emphasis(look.role(role))))
		}
		tui.PaintLeft(buffer, tui.NewRect(area.X, area.Y+uint16(row), area.Width, 1), tui.LineFromSpans(spans...))
	}
	return true
}
