package ops

import (
	"fmt"
	"strings"
)

// The board's token usage accessors (board/app.rs overview_member_usage and
// friends) over each squad's held meter. Ranges beyond the live rings read
// from the usage report, which joins with the Digest report reader.

func (r TokRange) liveWindow() (TokenWindow, bool) {
	switch r {
	case TokMinute, TokThirtyMinutes:
		return TokenWindow(r.Milliseconds()), true
	case TokFiveMinutes:
		return 300_000, true
	case TokTenMinutes:
		return 600_000, true
	case TokHour:
		return 3_600_000, true
	}
	return 0, false
}

func (a *boardApp) tokRange() TokRange {
	if snapshot := a.snapshot(); snapshot != nil {
		return a.liveWindowChoice().tokRange()
	}
	return TokHour
}

// homeMeter is a squad's meter while it still observes that room under the
// same policy.
func (a *boardApp) homeMeter(squad string) *boardMeter {
	if a.view == nil {
		return nil
	}
	rate, ok := a.view.homeRate[squad]
	meter := a.meters[squad]
	if !ok || meter == nil || meter.room != rate.input.room {
		return nil
	}
	policy := meter.settings
	policy.Window = rate.settings.Window
	if policy != rate.settings {
		return nil
	}
	return meter
}

// memberUsageObservation is the best reading of a member across squads:
// the most evidence, the longest span, then a complete one.
func (a *boardApp) memberUsageObservation(id string, window TokenWindow) (*boardMeter, rateReading, bool) {
	var best *boardMeter
	var bestReading rateReading
	var bestEvidence uint64
	if a.view == nil {
		return nil, bestReading, false
	}
	for _, squad := range sortedKeys(a.view.homeRate) {
		if !a.view.homeRate[squad].settings.Enabled {
			continue
		}
		meter := a.homeMeter(squad)
		if meter == nil {
			continue
		}
		reading, evidence, ok := meter.observation(id, window, a.nowMS)
		if !ok {
			continue
		}
		// max_by_key on (evidence, span, complete) keeps the last of equals.
		if best == nil || compareUsage(evidence, reading, bestEvidence, bestReading) >= 0 {
			best, bestReading, bestEvidence = meter, reading, evidence
		}
	}
	return best, bestReading, best != nil
}

func (a *boardApp) overviewMemberUsage(id string) (rateReading, bool) {
	reading, ok := a.memberUsageNow(id)
	if a.clock.marking() {
		a.markAt(fmt.Sprint(reading, ok), func() string { reading, ok := a.memberUsageNow(id); return fmt.Sprint(reading, ok) })
	}
	return reading, ok
}

// markAt marks text the board computed from a.nowMS (was): the clock
// computes it again at a later time to see whether the frame is current.
func (a *boardApp) markAt(was string, text func() string) {
	a.clock.shown(was, func(at uint64) string {
		now := a.nowMS
		a.nowMS = at
		defer func() { a.nowMS = now }()
		return text()
	})
}

func (a *boardApp) memberUsageNow(id string) (rateReading, bool) {
	if a.liveWindow() > liveHourMS {
		if a.retainedMember(id) == nil {
			return rateReading{}, false
		}
		n, partial := activityUsage(a.activityData.rows[id])
		return rateReading{tokens: valueOrZero(n), partial: partial, span: uint64(a.liveWindow())}, n != nil
	}
	window, ok := a.tokRange().liveWindow()
	if a.history.meter != nil {
		reading, _, seen := a.history.meter.observation(id, window, a.nowMS)
		if seen {
			return reading, true
		}
	}
	if !ok {
		return rateReading{}, false
	}
	_, reading, ok := a.memberUsageObservation(id, window)
	return reading, ok
}

func (a *boardApp) overviewMemberTrend(id string, bars int) []*float64 {
	trend := a.memberTrendNow(id, bars)
	if a.clock.marking() {
		a.markAt(trendText(trend), func() string { return trendText(a.memberTrendNow(id, bars)) })
	}
	return trend
}

func trendText(trend []*float64) string {
	var b strings.Builder
	for _, value := range trend {
		if value == nil {
			b.WriteString("-,")
			continue
		}
		fmt.Fprintf(&b, "%g,", *value)
	}
	return b.String()
}

func (a *boardApp) memberTrendNow(id string, bars int) []*float64 {
	if a.liveWindow() > liveHourMS {
		return a.retainedTrend(id, bars)
	}
	if m := a.history.meter; m != nil {
		if _, _, ok := m.observation(id, a.liveWindow(), a.nowMS); ok {
			return m.rate.memberTrend(id, a.nowMS, a.liveWindow(), bars)
		}
	}
	meter, _, ok := a.memberUsageObservation(id, a.liveWindow())
	if !ok {
		return make([]*float64, bars)
	}
	return meter.rate.memberTrend(id, a.nowMS, a.liveWindow(), bars)
}

// overviewSquadUsage sums each member once; it is partial unless every
// member reads complete.
func (a *boardApp) overviewSquadUsage(squad *OpsSquad) (uint64, bool, bool) {
	total, known := uint64(0), false
	partial := squad.Observation != ObservationComplete
	seen := map[string]bool{}
	for _, id := range squad.Members {
		if seen[id] {
			continue
		}
		seen[id] = true
		if reading, ok := a.overviewMemberUsage(id); ok {
			known, total = true, total+reading.tokens
			partial = partial || reading.partial
		} else {
			partial = true
		}
	}
	return total, partial, known
}

func compareUsage(evidence uint64, reading rateReading, otherEvidence uint64, other rateReading) int {
	switch {
	case evidence != otherEvidence:
		return map[bool]int{true: 1, false: -1}[evidence > otherEvidence]
	case reading.span != other.span:
		return map[bool]int{true: 1, false: -1}[reading.span > other.span]
	case reading.partial != other.partial:
		return map[bool]int{true: 1, false: -1}[!reading.partial]
	}
	return 0
}
