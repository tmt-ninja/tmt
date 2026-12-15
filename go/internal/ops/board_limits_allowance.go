package ops

import "slices"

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

// limitWeekly is a weekly window as of now with its worst projection.
type limitWeekly struct {
	left       float64
	resetsAtMs uint64
	worst      limitOutcome
}

// weeklyForecast is allowance.rs weekly for a sampled standing: none while
// no usable reading stands. The token line needs per-provider spend, which
// the held standings do not carry, so it projects nothing here.
func (s limitStanding) weeklyForecast(now uint64) *limitWeekly {
	if s.latest == nil {
		return nil
	}
	known := s.outlook(now).known
	if known == nil {
		return nil
	}
	left := known.weekly
	lines := make([]limitOutcome, 0, 4)
	for _, rate := range []*float64{s.rates.hours3, s.rates.hours6, s.rates.hours24, s.rates.sinceReset} {
		lines = append(lines, projectLimit(left.percent, left.resetsInMS, now, rate))
	}
	return &limitWeekly{left: left.percent, resetsAtMs: now + left.resetsInMS, worst: worstOutcome(lines)}
}
