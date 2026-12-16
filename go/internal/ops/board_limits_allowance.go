package ops

import (
	"slices"
	"sort"
)

// How fast a weekly window empties over several spans, and what each rate
// leaves at the reset (board/limits/allowance.rs). Pure; the clock is a
// parameter, so painting runs no timer and reads nothing.

// limitRates are percent of the weekly window used per hour, for the spans
// the sampled history covers.
type limitRates struct {
	hours3, hours6, hours24, sinceReset *float64
}

// allowanceCycle is the window's current cycle: back from the newest until
// the window refilled or a new cycle began.
func allowanceCycle(history []limitReading) []limitReading {
	if len(history) == 0 {
		return history
	}
	start := len(history) - 1
	for index := len(history) - 2; index >= 0; index-- {
		older, newer := history[index], history[index+1]
		if older.weekly.left < newer.weekly.left || newer.weekly.resetsAtMs > older.weekly.resetsAtMs+newCycleMS {
			break
		}
		start = index
	}
	return history[start:]
}

// allowanceRate is the endpoint rate of readings spanning at least minimum.
func allowanceRate(readings []limitReading, minimum uint64) *float64 {
	if len(readings) == 0 {
		return nil
	}
	first, newest := readings[0], readings[len(readings)-1]
	if newest.observedAtMs < first.observedAtMs || newest.observedAtMs-first.observedAtMs < minimum {
		return nil
	}
	hours := float64(newest.observedAtMs-first.observedAtMs) / float64(limitHourMS)
	return ptr(max(first.weekly.left-newest.weekly.left, 0) / hours)
}

// limitRatesOf are the measured rates of one provider's history. A span
// needs the history to cover at least half of it, and never under an hour.
func limitRatesOf(history []limitReading) limitRates {
	cycle := allowanceCycle(history)
	if len(cycle) == 0 {
		return limitRates{}
	}
	newest := cycle[len(cycle)-1]
	over := func(span uint64) *float64 {
		from := slices.IndexFunc(cycle, func(reading limitReading) bool { return newest.observedAtMs-reading.observedAtMs <= span })
		if from < 0 {
			return nil
		}
		return allowanceRate(cycle[from:], max(limitHourMS, span/2))
	}
	return limitRates{
		hours3:     over(3 * limitHourMS),
		hours6:     over(6 * limitHourMS),
		hours24:    over(24 * limitHourMS),
		sinceReset: allowanceRate(cycle, limitHourMS),
	}
}

type limitOutcomeKind int

const (
	outcomeUnknown limitOutcomeKind = iota
	outcomeLasts
	outcomeRunsOut
)

// limitOutcome is what one rate leaves when it holds to the reset: unknown,
// an amount left, or the time the window empties first.
type limitOutcome struct {
	kind      limitOutcomeKind
	left      float64
	runsOutAt uint64
}

// projectLimit spends left at rate per hour from now to the reset.
func projectLimit(left float64, resetsInMS, now uint64, rate *float64) limitOutcome {
	if rate == nil || *rate < 0 || *rate > 1e308 || *rate != *rate {
		return limitOutcome{}
	}
	remaining := left - *rate*(float64(resetsInMS)/float64(limitHourMS))
	if *rate > 0 && remaining <= 0 {
		return limitOutcome{kind: outcomeRunsOut, runsOutAt: now + uint64(left / *rate * float64(limitHourMS))}
	}
	return limitOutcome{kind: outcomeLasts, left: max(remaining, 0)}
}

// worstOutcome is the earliest empty time, then the least left.
func worstOutcome(lines []limitOutcome) limitOutcome {
	worst := limitOutcome{}
	for _, line := range lines {
		switch {
		case line.kind == outcomeUnknown:
		case worst.kind == outcomeUnknown,
			line.kind == outcomeRunsOut && (worst.kind != outcomeRunsOut || line.runsOutAt < worst.runsOutAt),
			line.kind == outcomeLasts && worst.kind == outcomeLasts && line.left < worst.left:
			worst = line
		}
	}
	return worst
}

// limitSpent is the tokens (input + output) a driver's members spent over
// the last 3 h and the last 24 h, from complete hourly cells only.
type limitSpent struct{ last3h, day uint64 }

// tokens is percent per hour the last 3 h of tokens would burn at the
// points per token the last 24 h cost: none without a 24 h rate or tokens.
func (r limitRates) tokens(spent *limitSpent) *float64 {
	if spent == nil || spent.day == 0 || r.hours24 == nil {
		return nil
	}
	perToken := *r.hours24 * 24 / float64(spent.day)
	return ptr(float64(spent.last3h) / 3 * perToken)
}

// seatSpent is one seat's tokens over the last 3 h and 24 h, only from a
// fresh day series of 24 complete hourly cells.
func seatSpent(points []historySlice, now uint64) *limitSpent {
	if len(points) != 24 || now-min(now, points[0].fromMS+24*limitHourMS) >= 2*limitHourMS {
		return nil
	}
	var spent limitSpent
	for i, point := range points {
		if !point.complete {
			return nil
		}
		tokens := point.inputTokens + point.outputTokens
		spent.day += tokens
		if i >= 21 {
			spent.last3h += tokens
		}
	}
	return &spent
}

// Held day series change on a new rollup or driver sample. A complete
// series becomes too old two hours after its last cell.
type spendProjection struct {
	at, expires uint64
	totals      map[string]limitSpent
}

// providerSpent is each driver's spend from the day series the Activity tab
// holds, a seat counted for the driver its member is on now
// (digest_dashboard/allowance.rs spent). Nothing is read for this; a missing
// day series, a seat with no known driver or an incomplete cell leaves the
// driver out, never as zero.
func (a *boardApp) providerSpent(now uint64) map[string]limitSpent {
	data := &a.activityData
	if a.view == nil || data.window != DigestDay || data.span != 0 && data.span != 86400000 || data.rows == nil {
		return nil
	}
	if held := data.spend; held.totals != nil && now >= held.at && now < held.expires {
		a.clock.changesAt(held.expires)
		return held.totals
	}
	expires := uint64(clockNever)
	drivers := map[string]string{}
	names := make([]string, 0, len(a.view.homeRate))
	for name, rate := range a.view.homeRate {
		if rate.settings.Enabled {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		meter := a.homeMeter(name)
		if meter == nil {
			continue
		}
		for id := range data.rows {
			if driver, ok := meter.rate.currentDriverOf(id); ok {
				drivers[id] = driver
			}
		}
	}
	// A driver with any seat lacking a usable series has no honest total.
	totals := map[string]*limitSpent{}
	for id, points := range data.rows {
		driver, ok := drivers[id]
		if !ok {
			continue
		}
		total, held := totals[driver]
		if !held {
			total = &limitSpent{}
		}
		if seat := seatSpent(points, now); total != nil && seat != nil {
			expires = min(expires, points[0].fromMS+26*limitHourMS)
			total = &limitSpent{total.last3h + seat.last3h, total.day + seat.day}
		} else {
			total = nil
		}
		totals[driver] = total
	}
	spent := map[string]limitSpent{}
	for driver, total := range totals {
		if total != nil {
			spent[driver] = *total
		}
	}
	// Only holdRollups publishes immutable rows and invalidates spend on
	// replacement. Unretained series may still change in place.
	if data.retained != nil {
		data.spend = spendProjection{at: now, expires: expires, totals: spent}
	}
	a.clock.changesAt(expires)
	return spent
}

// limitWeekly is a weekly window as of now with its worst projection.
type limitWeekly struct {
	left       float64
	resetsAtMs uint64
	worst      limitOutcome
}

// weeklyForecast is allowance.rs weekly for a sampled standing: none while
// no usable reading stands. Spend is per driver, never per account, so a
// standing that names an account has no token line.
func (s limitStanding) weeklyForecast(now uint64, spent map[string]limitSpent) *limitWeekly {
	if s.latest == nil {
		return nil
	}
	known := s.outlook(now).known
	if known == nil {
		return nil
	}
	left := known.weekly
	var driverSpent *limitSpent
	if held, ok := spent[s.provider.driver]; ok && !s.provider.namesAccount() {
		driverSpent = &held
	}
	lines := make([]limitOutcome, 0, 5)
	for _, rate := range []*float64{s.rates.hours3, s.rates.hours6, s.rates.hours24, s.rates.tokens(driverSpent), s.rates.sinceReset} {
		lines = append(lines, projectLimit(left.percent, left.resetsInMS, now, rate))
	}
	return &limitWeekly{left: left.percent, resetsAtMs: now + left.resetsInMS, worst: worstOutcome(lines)}
}
