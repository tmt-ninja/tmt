package ops

import (
	"iter"
	"sort"
)

// Bounded closed windows from Core's retained tier (rate/history/rollup.rs)
// and the rate's retained view of them (rate.rs seed_retained). The
// history reader that admits them joins with the run loop; the board keeps
// what it was given.

type rollupRequest struct{ eachMS, rangeMS uint64 }

func newRollupRequest(eachMS, rangeMS uint64) (rollupRequest, bool) {
	return rollupRequest{eachMS, rangeMS}, rollupAdmits(eachMS, rangeMS)
}

func (r rollupRequest) buckets() int { return int(r.rangeMS / r.eachMS) }

type rollupSeed struct {
	request              rollupRequest
	through, fineThrough uint64
	sampled              *uint64
	latest               any
	buckets              []historySlice
}

type rateRetained struct {
	request rollupRequest
	through uint64
	buckets []rateBucket
	splits  map[uint64]map[uint16]uint64
}

// sourceBridge is whether complete fine intervals cover [from, through).
func (m *rateMember) sourceBridge(from, through uint64) bool {
	if through < from {
		return false
	}
	var intervals [][2]uint64
	for _, bucket := range m.buckets {
		if bucket.sourceFrom == nil || bucket.slot == nil || !bucket.history || bucket.coveredMS == nil {
			continue
		}
		start, end := *bucket.sourceFrom, (*bucket.slot+1)*rateSlotMS
		if end < start {
			continue
		}
		if !bucket.gap && uint64(*bucket.coveredMS) == end-start && end > from && start < through {
			intervals = append(intervals, [2]uint64{start, end})
		}
	}
	sort.Slice(intervals, func(i, j int) bool {
		if intervals[i][0] != intervals[j][0] {
			return intervals[i][0] < intervals[j][0]
		}
		return intervals[i][1] < intervals[j][1]
	})
	cursor := from
	for _, interval := range intervals {
		if interval[0] > cursor {
			break
		}
		cursor = max(cursor, interval[1])
	}
	return cursor >= through
}

func (r *boardRate) seedRetained(input rateInput, seeds map[string]*rollupSeed, now uint64) {
	r.retain(input)
	for _, id := range sortedKeys(input.resumes) {
		state := r.member(id)
		state.retained = nil
		seed := seeds[id]
		if seed == nil || seed.through > now {
			continue
		}
		latest, hasLatest := readRateCounter(seed.latest)
		var latestRef *rateCounter
		if hasLatest {
			latestRef = &latest
		}
		linked := hasLatest && latest.complete && state.previous != nil && *state.previous == latest &&
			seed.sampled != nil && state.sourceBridge(seed.through, seed.fineThrough)
		providers := state.historyProviders(seed.buckets, latestRef, linked)
		retained := &rateRetained{request: seed.request, through: seed.through, splits: map[uint64]map[uint16]uint64{}}
		for index, slice := range seed.buckets {
			attribution := providers[index]
			slot := (slice.toMS - 1) / rateSlotMS
			if attribution.provider == providerMixed {
				retained.splits[slot] = attribution.parts
			}
			bucket := rateBucket{slot: ptr(slot), tokens: slice.inputTokens + slice.outputTokens, provider: attribution.provider,
				evidence: slice.complete || slice.coveredMS > 0, gap: !slice.complete || slice.gap || slice.discontinuous,
				sourceFrom: ptr(slice.fromMS), history: true}
			if slice.coveredMS <= uint64(^uint32(0)) {
				bucket.coveredMS = ptr(uint32(slice.coveredMS))
			}
			retained.buckets = append(retained.buckets, bucket)
		}
		state.retained = retained
	}
}

// providerTokensIn reads verified portions from either ring without building
// a temporary map for each single-provider bucket.
func providerTokensIn(bucket rateBucket, splits map[uint64]map[uint16]uint64) iter.Seq2[uint16, uint64] {
	return func(yield func(uint16, uint64) bool) {
		if bucket.provider.kind == 1 {
			yield(bucket.provider.driver, bucket.tokens)
		} else if bucket.provider == providerMixed && bucket.slot != nil {
			for driver, tokens := range splits[*bucket.slot] {
				if !yield(driver, tokens) {
					return
				}
			}
		}
	}
}

// historyRead is one history response for the home meters
// (refresh::HistoryRead): recent seeds, the chart's retained rollups and
// the observed rows the meters sample with it.
type historyRead struct {
	seeds        map[string]*historySeed
	reseedRecent bool
	retained     map[string]*rollupSeed
}

// applyHistory seeds each enabled home meter from a read, then samples it.
func (a *boardApp) applyHistory(read historyRead) bool {
	if a.view == nil || a.view.home == nil {
		return false
	}
	changed := false
	if read.retained != nil {
		a.holdRollups(read.retained, a.nowMS)
		changed = true
	}
	for _, name := range sortedKeys(a.view.homeRate) {
		current := a.view.homeRate[name]
		meter := a.meters[name]
		if !current.settings.Enabled || meter == nil || meter.room != current.input.room {
			continue
		}
		if read.reseedRecent {
			meter.seed(current.input, read.seeds, a.nowMS, false)
		}
		if read.retained != nil {
			meter.rate.seedRetained(current.input, read.retained, a.nowMS)
		}
		input := current.input
		meter.sample(&input, a.nowMS)
		changed = true
	}
	if changed {
		a.activityData.spend = spendProjection{}
	}
	if changed && a.chart != nil {
		// project_usage: the series is projected again from the new evidence.
		a.chart.observed = nil
	}
	return changed
}
